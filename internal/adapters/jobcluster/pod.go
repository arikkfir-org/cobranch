package jobcluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kjson "sigs.k8s.io/json"

	"cobranch.dev/internal/adapters/cloudaccess"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/runner"
)

// Where every container of a run finds the run.
const (
	// workspace is the directory every container shares, into which the checkout fetches the commit.
	workspace = "/workspace"
	// runDir holds event.json and, for a script, the script, from the run's Secret.
	runDir = "/cobranch"
)

// The run's Secret's keys beside its variables, which are environment variables' names and so never hold a dot.
const (
	keyEvent  = "cobranch.event.json"
	keyScript = "cobranch.script"
	// keyMasked holds the values its logs never show, as a JSON list, for Logs.
	keyMasked = "cobranch.masked"
)

// The volumes the controller adds to every run's pod.
const (
	volumeWorkspace = "cobranch-workspace"
	volumeRun       = "cobranch-run"
	// volumeArtifact starts the name of each volume a run keeps an artifact in, which its number among them ends.
	volumeArtifact = "cobranch-artifact-"
	// volumeTake starts the name of each volume that holds an artifact the run takes, likewise.
	volumeTake = "cobranch-take-"
	// volumeImage holds the artifact an image root's or a bucket root's pod unpacks.
	volumeImage = "cobranch-image"
	// volumeCloud holds the credential files of the clouds the job names, and volumeCloudState what the clouds' tools
	// keep of their own.
	volumeCloud      = "cobranch-cloud"
	volumeCloudState = "cobranch-cloud-state"
)

// CloudDir is where a run's containers find the credential files of the clouds its job names, and Cobranch's write them.
const CloudDir = "/cobranch-cloud"

// cloudStateDir is where the job's containers' cloud tools keep their own state, whoever they run as: a stock image's
// home is rarely its user's to write, and gcloud runs no command without a directory it can write.
const cloudStateDir = "/cobranch-cloud-state"

// ArtifactsDir is where the artifacts' container finds each artifact's volume, by the artifact's name.
const ArtifactsDir = "/cobranch-artifacts"

// WorkspaceDir is the workspace, where the artifacts' container reads an artifact whose source is in it.
const WorkspaceDir = workspace

// TakesDir is where the container that restores taken artifacts finds each one's volume, by the artifact's name.
const TakesDir = "/cobranch-takes"

// Start creates the run's pod in its organization's namespace, then its Secret, which the pod owns and waits for
// (runner.Cluster). A pod left by an earlier attempt, which may have started with an older token, is removed instead,
// and the run starts again once its claim lapses.
func (c *Cluster) Start(ctx context.Context, l runner.Launch) error {
	return c.start(ctx, runs, l, l.Run.Subject())
}

// The parts of a delivery's pod that run its Terraform roots.
const (
	// containerTerraform runs `cobranch terraform` in the repository's image, and containerTools copies Cobranch's
	// binary there first, into volumeTools, mounted at toolsDir, which is also the Terraform container's home: the
	// image's own may not be the pod's user's to write.
	containerTerraform = "terraform"
	containerTools     = "cobranch-tools"
	volumeTools        = "cobranch-tools"
	toolsDir           = "/cobranch-tools"
)

// StartRender creates one of a delivery's pods, with the delivery's commit checked out first when the pod asks for it,
// and its Secret, as Start does a run's (deliverer.Pods): its Terraform roots, run by `cobranch terraform` in the
// repository's image, into which an init container copies Cobranch's binary, or without any Cobranch's own command,
// `cobranch render` or `cobranch release`, in Cobranch's own image. The Terraform container alone gets its variables. A
// pod already there for the same key is the same root's, and is kept, never removed.
func (c *Cluster) StartRender(ctx context.Context, r deliverer.Render) error {
	render := corev1.Container{Name: "render", Image: c.cfg.CheckoutImage, Args: r.Args, Resources: c.cfg.RenderResources}
	pod := corev1.PodSpec{Containers: []corev1.Container{render}}
	l := runner.Launch{Run: runner.Run{ID: r.ID, OrgID: r.OrgID}, Env: r.Env, MaskedValues: r.MaskedValues, Checkout: r.Checkout,
		Timeout: r.Timeout}
	if t := r.Terraform; t != nil {
		tools := corev1.VolumeMount{Name: volumeTools, MountPath: toolsDir}
		terraform := corev1.Container{Name: containerTerraform, Image: t.Image, Command: []string{toolsDir + "/cobranch", "terraform"},
			Env: []corev1.EnvVar{{Name: "HOME", Value: toolsDir}}, VolumeMounts: []corev1.VolumeMount{tools}, Resources: c.cfg.TerraformResources}
		pod.Volumes = []corev1.Volume{{Name: volumeTools, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}
		pod.InitContainers = []corev1.Container{{Name: containerTools, Image: c.cfg.CheckoutImage, Args: []string{"install"},
			VolumeMounts: []corev1.VolumeMount{tools}, Resources: c.cfg.RenderResources}}
		pod.Containers = []corev1.Container{terraform}
		l.ContainerEnv = map[string]map[string]string{containerTerraform: t.Env}
	}
	if a := r.Artifact; a != nil {
		c.mountArtifact(&pod, volumeImage, a.Target, takeSize(a.Size))
	}
	spec, err := json.Marshal(pod)
	if err != nil {
		return fmt.Errorf("encoding pod %s: %w", r.ID, err)
	}
	l.Pod = spec
	return c.start(ctx, renders, l, r.Subject)
}

// start creates the pod of the workload l launches, which says it runs for subject, and its Secret.
func (c *Cluster) start(ctx context.Context, w workload, l runner.Launch, subject runner.Subject) (err error) {
	ctx, span := tracer.Start(ctx, "jobcluster.Cluster.Start", w.attrs(l.Run.OrgID, l.Run.ID))
	defer span.End()
	defer func() { record(span, err) }()
	pod, err := c.podOf(l, w)
	if err == nil {
		describe(&pod.ObjectMeta, w.kind, l.Run.OrgID, subject)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", runner.ErrRefused, err)
	}
	ns, name := c.namespace(l.Run.OrgID), w.name(l.Run.ID)
	createdPod, err := c.client.CoreV1().Pods(ns).Create(ctx, pod, metav1.CreateOptions{FieldManager: fieldManager})
	switch {
	case apierrors.IsAlreadyExists(err) && w.keepsEarlier:
		return c.keepEarlier(ctx, l, ns, name)
	case apierrors.IsAlreadyExists(err):
		if err := c.remove(ctx, ns, name); err != nil {
			return err
		}
		return fmt.Errorf("pod %s from an earlier attempt was still there; it is removed, and starts again", name)
	case apierrors.IsNotFound(err):
		c.forget(l.Run.OrgID)
		return fmt.Errorf("creating pod %s in namespace %s, which isn't there: %w", name, ns, err)
	case err != nil:
		return classify(err, "creating pod "+name)
	}
	secret, err := secretOf(l, createdPod)
	if err != nil {
		return err
	}
	secrets := c.client.CoreV1().Secrets(ns)
	if _, err = secrets.Create(ctx, secret, metav1.CreateOptions{FieldManager: fieldManager}); apierrors.IsAlreadyExists(err) {
		_, err = secrets.Update(ctx, secret, metav1.UpdateOptions{FieldManager: fieldManager})
	}
	if err != nil {
		return classify(err, "creating Secret "+name)
	}
	return nil
}

// keepEarlier keeps a pod that is there already for the workload l launches, as when a second controller starts a root
// the first one started: it runs once, and its Secret, which a pod waits for, is made, owned by that pod, only when it
// isn't there. One that is stays as it is, with the token the pod started with.
func (c *Cluster) keepEarlier(ctx context.Context, l runner.Launch, ns, name string) error {
	earlier, err := c.client.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("reading pod %s, which is there already: %w", name, err)
	}
	secret, err := secretOf(l, earlier)
	if err != nil {
		return err
	}
	_, err = c.client.CoreV1().Secrets(ns).Create(ctx, secret, metav1.CreateOptions{FieldManager: fieldManager})
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return classify(err, "creating Secret "+name)
	}
	return nil
}

// classify names why the cluster refused to create an object: ErrNoRoom for the quota, ErrRefused for a spec it, or
// its admission, refuses, with the cluster's message, and the error as it is otherwise.
func classify(err error, what string) error {
	var status apierrors.APIStatus
	message := err.Error()
	if errors.As(err, &status) {
		message = status.Status().Message
	}
	switch {
	case apierrors.IsForbidden(err) && strings.Contains(message, "exceeded quota"):
		return fmt.Errorf("%s: %w: %s", what, runner.ErrNoRoom, message)
	case apierrors.IsInvalid(err), apierrors.IsForbidden(err) && (strings.Contains(message, "violates PodSecurity") ||
		strings.Contains(message, "denied request")):
		return fmt.Errorf("%w: %s", runner.ErrRefused, message)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// podOf is the workload's pod: its pod spec, or a script's container, with what every run and render needs.
func (c *Cluster) podOf(l runner.Launch, w workload) (*corev1.Pod, error) {
	spec, err := specOf(l)
	if err != nil {
		return nil, err
	}
	for _, v := range spec.Volumes {
		if v.Name == volumeWorkspace || v.Name == volumeRun || v.Name == volumeCloud || v.Name == volumeCloudState || strings.HasPrefix(v.Name, volumeArtifact) ||
			strings.HasPrefix(v.Name, volumeTake) {
			return nil, fmt.Errorf("its pod's volume %s takes a name of Cobranch's own", v.Name)
		}
	}
	deadline := int64(l.Timeout / time.Second)
	spec.RestartPolicy, spec.ActiveDeadlineSeconds = corev1.RestartPolicyNever, &deadline
	spec.EnableServiceLinks, spec.AutomountServiceAccountToken = new(false), new(false)
	// The namespace holds the installation's image pull secrets for agents' pods; a run never pulls with them, even one
	// queued before jobs refused them.
	spec.ImagePullSecrets = nil
	spec.NodeSelector, spec.Tolerations, spec.Affinity = c.cfg.NodeSelector, c.cfg.Tolerations, c.cfg.Affinity
	spec.SecurityContext = podSecurity(spec.SecurityContext)
	spec.Volumes = append(spec.Volumes,
		corev1.Volume{Name: volumeWorkspace, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		corev1.Volume{Name: volumeRun, VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
			SecretName: w.name(l.Run.ID), DefaultMode: new(int32(0o444)),
			Items: []corev1.KeyToPath{{Key: keyEvent, Path: "event.json"}, {Key: keyScript, Path: "script"}}}}})
	cloud, err := c.cloudAccess(&spec, l)
	if err != nil {
		return nil, err
	}
	restore := c.takeArtifacts(&spec, l)
	c.keepArtifacts(&spec, l)
	if restore != nil {
		// After the check that the run can keep its own, which fails sooner.
		spec.InitContainers = slices.Insert(spec.InitContainers, min(len(l.Artifacts), 1), *restore)
	}
	// Before the job's own init containers, which sign in as its containers do.
	spec.InitContainers = slices.Concat(cloud, spec.InitContainers)
	if l.Checkout {
		checkout := corev1.Container{Name: "cobranch-checkout", Image: c.cfg.CheckoutImage, Args: []string{"checkout"}}
		spec.InitContainers = append([]corev1.Container{checkout}, spec.InitContainers...)
	}
	secret := w.name(l.Run.ID)
	env := envOf(l.Env, secret)
	for i := range spec.InitContainers {
		dress(&spec.InitContainers[i], slices.Concat(env, envOf(l.ContainerEnv[spec.InitContainers[i].Name], secret)))
	}
	for i := range spec.Containers {
		dress(&spec.Containers[i], slices.Concat(env, envOf(l.ContainerEnv[spec.Containers[i].Name], secret)))
	}
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: w.name(l.Run.ID), Namespace: c.namespace(l.Run.OrgID),
		Labels: map[string]string{w.label: l.Run.ID.String()}}, Spec: spec}, nil
}

// cloudAccess gives the pod what signs the job's containers in to the clouds the job names, and answers Cobranch's
// containers that do it, none for a job that names none: a volume in memory, which the job's containers read at
// CloudDir, a container that writes each cloud's credential file and the run's ID token there first, and a sidecar that
// replaces the token before it expires. The job's containers get the variables that point the cloud's tools at the file,
// and at a directory of their own to write in.
func (c *Cluster) cloudAccess(spec *corev1.PodSpec, l runner.Launch) ([]corev1.Container, error) {
	if l.Cloud == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(l.Cloud)
	if err != nil {
		return nil, fmt.Errorf("encoding its clouds: %w", err)
	}
	spec.Volumes = append(spec.Volumes,
		corev1.Volume{Name: volumeCloud, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{
			Medium: corev1.StorageMediumMemory, SizeLimit: new(resource.MustParse("1Mi"))}}},
		corev1.Volume{Name: volumeCloudState, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
	credentials := CloudDir + "/" + cloudaccess.GoogleCredentials
	env := []corev1.EnvVar{{Name: "GOOGLE_APPLICATION_CREDENTIALS", Value: credentials},
		{Name: "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE", Value: credentials}, {Name: "CLOUDSDK_CONFIG", Value: cloudStateDir + "/gcloud"}}
	for _, containers := range [][]corev1.Container{spec.InitContainers, spec.Containers} {
		for i := range containers {
			// A mount of the job's own would let it write the token's volume, or hide it.
			if slices.ContainsFunc(containers[i].VolumeMounts, func(m corev1.VolumeMount) bool {
				return m.Name == volumeCloud || m.Name == volumeCloudState || m.MountPath == CloudDir || m.MountPath == cloudStateDir
			}) {
				return nil, fmt.Errorf("its pod's container %s mounts a volume or a path of Cobranch's own, for its clouds", containers[i].Name)
			}
			// First, so that a value the job set itself wins.
			containers[i].Env = slices.Concat(env, containers[i].Env)
			containers[i].VolumeMounts = append(containers[i].VolumeMounts, corev1.VolumeMount{Name: volumeCloud, MountPath: CloudDir, ReadOnly: true},
				corev1.VolumeMount{Name: volumeCloudState, MountPath: cloudStateDir})
		}
	}
	signIn := corev1.Container{Name: runner.CloudSignInContainer, Image: c.cfg.CheckoutImage, Args: []string{"cloud-sign-in"}, Resources: cobranchResources,
		Env:          []corev1.EnvVar{{Name: runner.CloudVariable, Value: string(encoded)}},
		VolumeMounts: []corev1.VolumeMount{{Name: volumeCloud, MountPath: CloudDir}}}
	sidecar := signIn
	sidecar.Name, sidecar.Args, sidecar.RestartPolicy = runner.CloudContainer, []string{"cloud"}, new(corev1.ContainerRestartPolicyAlways)
	return []corev1.Container{signIn, sidecar}, nil
}

// cobranchResources are the artifacts' and the clouds' containers': they stream, so they stay small, and their own keep the
// namespace's defaults, sized for a job, from counting twice.
var cobranchResources = corev1.ResourceRequirements{
	Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("32Mi")},
	Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")}}

// keepArtifacts gives the pod what keeps the run's artifacts: for each, a volume of its size mounted at its source in
// the job's containers, unless its source is in the workspace, a container that checks first that the run can keep
// them, and a sidecar of Cobranch's that archives and uploads them once the job's containers end. The pod's grace period is the run's timeout, since
// Kubernetes gives the sidecar no longer to upload.
func (c *Cluster) keepArtifacts(spec *corev1.PodSpec, l runner.Launch) {
	if len(l.Artifacts) == 0 {
		return
	}
	sidecar := corev1.Container{Name: runner.ArtifactsContainer, Image: c.cfg.CheckoutImage, Args: []string{"artifacts"},
		RestartPolicy: new(corev1.ContainerRestartPolicyAlways), Resources: cobranchResources, SecurityContext: c.asRoot("DAC_OVERRIDE")}
	for i, a := range l.Artifacts {
		// A volume there would hide the checkout's files: the sidecar reads the workspace, which every container holds.
		if strings.HasPrefix(a.Source, workspace+"/") {
			continue
		}
		name := volumeArtifact + strconv.Itoa(i)
		c.mountArtifact(spec, name, a.Source, a.Size)
		sidecar.VolumeMounts = append(sidecar.VolumeMounts, corev1.VolumeMount{Name: name, MountPath: ArtifactsDir + "/" + a.Name, ReadOnly: true})
	}
	check := corev1.Container{Name: runner.ArtifactsCheckContainer, Image: c.cfg.CheckoutImage, Args: []string{"artifacts-check"}, Resources: cobranchResources}
	spec.InitContainers = append(slices.Concat([]corev1.Container{check}, spec.InitContainers), sidecar)
	spec.TerminationGracePeriodSeconds = spec.ActiveDeadlineSeconds
}

// mountArtifact gives the pod a volume of size bytes for an artifact, mounted at dir in every container it has so far.
func (c *Cluster) mountArtifact(spec *corev1.PodSpec, name, dir string, size int64) {
	var class *string
	if c.cfg.ArtifactStorageClass != "" {
		class = &c.cfg.ArtifactStorageClass
	}
	claim := corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, StorageClassName: class,
		Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: *resource.NewQuantity(size, resource.BinarySI)}}}
	spec.Volumes = append(spec.Volumes, corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{
		Ephemeral: &corev1.EphemeralVolumeSource{VolumeClaimTemplate: &corev1.PersistentVolumeClaimTemplate{Spec: claim}}}})
	for _, containers := range [][]corev1.Container{spec.InitContainers, spec.Containers} {
		for j := range containers {
			containers[j].VolumeMounts = append(containers[j].VolumeMounts, corev1.VolumeMount{Name: name, MountPath: dir})
		}
	}
}

// asRoot is the security context of a container of Cobranch's that reads or writes a job's files whoever owns them:
// root with only capabilities, each one the baseline Pod Security Standard allows. None where the namespaces enforce
// restricted, which refuses root: the container then runs as the pod does.
func (c *Cluster) asRoot(capabilities ...corev1.Capability) *corev1.SecurityContext {
	if c.cfg.PodSecurity == "restricted" {
		return nil
	}
	return &corev1.SecurityContext{RunAsUser: new(int64(0)), RunAsNonRoot: new(false),
		Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}, Add: capabilities}}
}

// takeSize is the size of the volume an artifact whose archive is size bytes unpacks into: the archive, a tenth of
// it and 64 MiB, its file system's own.
func takeSize(size int64) int64 { return size + size/10 + 64<<20 }

// takeArtifacts gives the pod a volume for each artifact the run takes, mounted at its target in the job's containers,
// and answers the container of Cobranch's that unpacks them there first: none for a run that takes none.
func (c *Cluster) takeArtifacts(spec *corev1.PodSpec, l runner.Launch) *corev1.Container {
	if len(l.Takes) == 0 {
		return nil
	}
	restore := corev1.Container{Name: runner.ArtifactsRestoreContainer, Image: c.cfg.CheckoutImage, Args: []string{"artifacts-restore"},
		Resources: cobranchResources, SecurityContext: c.asRoot("CHOWN", "DAC_OVERRIDE", "FOWNER")}
	for i, t := range l.Takes {
		name := volumeTake + strconv.Itoa(i)
		c.mountArtifact(spec, name, t.Target, takeSize(t.Size))
		restore.VolumeMounts = append(restore.VolumeMounts, corev1.VolumeMount{Name: name, MountPath: TakesDir + "/" + t.Name})
	}
	return &restore
}

// specOf is the run's job's pod spec, or a pod of one container that runs the script in the image.
func specOf(l runner.Launch) (corev1.PodSpec, error) {
	if l.Pod == nil {
		return corev1.PodSpec{Containers: []corev1.Container{{Name: "main", Image: l.Image,
			Command: []string{"bash", "-eo", "pipefail", runDir + "/script"}}}}, nil
	}
	// Decoded as Kubernetes decodes it, matching field names case-sensitively and refusing unknown and repeated ones:
	// jobs checked the spec's fields by their exact names, and encoding/json would also take a field spelt otherwise,
	// such as Env for env, past those checks.
	var spec corev1.PodSpec
	strict, err := kjson.UnmarshalStrict(l.Pod, &spec)
	if err == nil {
		err = errors.Join(strict...)
	}
	if err != nil {
		return spec, fmt.Errorf("its pod isn't a pod spec: %w", err)
	}
	return spec, nil
}

// podSecurity is a pod's security context with the restricted Pod Security Standard's pod half where the job set
// none: not root, as Cobranch's image's user unless the job names another, and the runtime's seccomp profile.
func podSecurity(sc *corev1.PodSecurityContext) *corev1.PodSecurityContext {
	if sc == nil {
		sc = &corev1.PodSecurityContext{}
	}
	if sc.RunAsNonRoot == nil {
		sc.RunAsNonRoot = new(true)
	}
	if sc.RunAsUser == nil {
		sc.RunAsUser, sc.RunAsGroup = new(int64(65532)), new(int64(65532))
	}
	if sc.FSGroup == nil {
		sc.FSGroup = new(int64(65532))
	}
	if sc.SeccompProfile == nil {
		sc.SeccompProfile = &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}
	}
	return sc
}

// dress gives a container what every container of a run gets: the run's variables after its own, so that they win,
// the workspace, where it starts unless it names a directory, and the run's files, and the restricted Pod Security
// Standard's container half where the job set none.
func dress(container *corev1.Container, env []corev1.EnvVar) {
	container.Env = append(container.Env, env...)
	if !slices.ContainsFunc(container.VolumeMounts, func(m corev1.VolumeMount) bool { return m.MountPath == workspace }) {
		container.VolumeMounts = append(container.VolumeMounts, corev1.VolumeMount{Name: volumeWorkspace, MountPath: workspace})
	}
	container.VolumeMounts = append(container.VolumeMounts, corev1.VolumeMount{Name: volumeRun, MountPath: runDir, ReadOnly: true})
	if container.WorkingDir == "" {
		container.WorkingDir = workspace
	}
	if container.SecurityContext == nil {
		container.SecurityContext = &corev1.SecurityContext{}
	}
	if container.SecurityContext.AllowPrivilegeEscalation == nil {
		container.SecurityContext.AllowPrivilegeEscalation = new(false)
	}
	if container.SecurityContext.Capabilities == nil {
		container.SecurityContext.Capabilities = &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}
	}
}

// envOf is variables, Cobranch's and the job's secrets or one container's own, each read from the run's Secret,
// secret, in order.
func envOf(variables map[string]string, secret string) []corev1.EnvVar {
	names := make([]string, 0, len(variables))
	for name := range variables {
		names = append(names, name)
	}
	slices.Sort(names)
	env := make([]corev1.EnvVar, 0, len(names))
	for _, name := range names {
		env = append(env, corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: secret}, Key: name}}})
	}
	return env
}

// secretOf is the run's Secret, which pod owns: its variables, each container's own, its event, its script, and the
// values its logs mask.
func secretOf(l runner.Launch, pod *corev1.Pod) (*corev1.Secret, error) {
	masked, err := json.Marshal(l.MaskedValues)
	if err != nil {
		return nil, fmt.Errorf("encoding run %s's masked values: %w", l.Run.ID, err)
	}
	data := map[string][]byte{keyEvent: l.Run.Event, keyScript: []byte(l.Script), keyMasked: masked}
	for name, value := range l.Env {
		data[name] = []byte(value)
	}
	for _, variables := range l.ContainerEnv {
		for name, value := range variables {
			data[name] = []byte(value)
		}
	}
	owner := metav1.OwnerReference{APIVersion: "v1", Kind: "Pod", Name: pod.Name, UID: pod.UID}
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: pod.Name, Namespace: pod.Namespace, Labels: pod.Labels,
		OwnerReferences: []metav1.OwnerReference{owner}}, Type: corev1.SecretTypeOpaque, Data: data}, nil
}
