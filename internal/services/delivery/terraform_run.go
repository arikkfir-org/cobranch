package delivery

// TerraformAction is what a delivery's pod does with its Terraform roots.
type TerraformAction string

// What a pod does with its Terraform roots: a delivery of a commit plans each, in order, and applies the plan when it
// holds changes; a look does the same for what drifted since; a teardown destroys them, last first, each with its
// workspace.
const (
	TerraformDeliver TerraformAction = "deliver"
	TerraformLook    TerraformAction = "look"
	TerraformDestroy TerraformAction = "destroy"
)

// TerraformRun is what a delivery's pod runs of Terraform, as the controller hands it over: what to do, the command
// that does it, the workspace each root selects, and the roots, in the order /cobranch.yaml lists them.
type TerraformRun struct {
	Action    TerraformAction    `json:"action"`
	Command   string             `json:"command"`
	Workspace string             `json:"workspace"`
	Roots     []TerraformRunRoot `json:"roots"`
}

// TerraformRunRoot is one root of a TerraformRun: its name, its directory in the checkout, its input variables, and
// the environment variables its commands alone get, their secrets read.
type TerraformRunRoot struct {
	Name string            `json:"name"`
	Path string            `json:"path"`
	Vars map[string]string `json:"vars,omitempty"`
	Env  map[string]string `json:"env,omitempty"`
}
