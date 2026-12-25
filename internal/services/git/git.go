// Package git is the domain of Git hosting: a repository's refs and packs, the pushes that move them, the commits they
// bring and the principals behind those, and which pushes Cobranch accepts. It knows nothing of Git's protocol, the
// git CLI, HTTP or PostgreSQL: the Git server reads snapshots and records push manifests, and the push worker
// processes them, through its port, Store
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/git-hosting.mdx, "A push").
package git

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// DefaultBranch is every repository's default branch, which its HEAD names; nobody changes it.
const DefaultBranch = "main"

// ZeroSHA is the object name Git gives a ref that a push creates (its old value) or deletes (its new one).
const ZeroSHA = "0000000000000000000000000000000000000000"

// Ref is one of a repository's refs and the object it names.
type Ref struct {
	Name string
	SHA  string
}

// Snapshot is what a fetch serves from: a repository's refs and its active packs, read at one moment, so every ref's
// objects are in a pack it lists. Its packs carry their Name and Upload.
type Snapshot struct {
	Refs  []Ref
	Packs []Pack
}

// Pack is a pack of a repository's objects as the bucket holds it: git/<repo-id>/<Upload>/<Name>.pack and its .idx. A
// pack's name is its content's hash, so a push that brings the same objects again brings a pack of the same name; each
// upload of a pack's files has an ID of its own, so maintenance deletes only an upload no row lists.
type Pack struct {
	Name     string
	UploadID uuid.UUID
	Size     int64
	Objects  int64
}

// RefUpdate is one ref a push moves, from Old to New; ZeroSHA as Old creates the ref, as New deletes it.
type RefUpdate struct {
	Name string
	Old  string
	New  string
}

// Person is a commit's author or committer as the commit writes them, with the zone their time was written in, such
// as +0200.
type Person struct {
	Name  string
	Email string
	At    time.Time
	Zone  string
}

// Commit is a commit a push brings, read whole from its object.
type Commit struct {
	SHA       string
	Tree      string
	Parents   []string
	Author    Person
	Committer Person
	Message   string
	// Signature is the commit's signature as written, kept and not yet checked; empty when unsigned.
	Signature string
}

// Transport is how a push reached the Git server.
type Transport string

// The transports.
const (
	TransportHTTPS Transport = "https"
	TransportSSH   Transport = "ssh"
	// TransportAPI is a merge or a branch deletion a principal asked Cobranch for, which the Git server made.
	TransportAPI Transport = "api"
)

// ArchiveCause is why a branch was archived.
type ArchiveCause string

// The causes.
const (
	// ArchiveRequested is a branch someone asked Cobranch to archive.
	ArchiveRequested ArchiveCause = "request"
	// ArchivePushed is a branch whose ref a client's push deleted.
	ArchivePushed ArchiveCause = "push"
	// ArchiveMerged is a branch merged at its head that Cobranch archived, as its repository's policy says.
	ArchiveMerged ArchiveCause = "merged"
	// ArchiveInactive is a branch nobody worked on for long enough that Cobranch archived, as its repository's policy
	// says.
	ArchiveInactive ArchiveCause = "inactive"
)

// ArchiveCauseOf is why a push over transport that removes a branch's ref archives the branch: someone asked Cobranch
// to, or a client's push deleted the ref.
func ArchiveCauseOf(transport Transport) ArchiveCause {
	if transport == TransportAPI {
		return ArchiveRequested
	}
	return ArchivePushed
}

// Push is a push's manifest, which the Git server records once Git has checked its objects: who pushed,
// the refs it moves, its pack (nil when it only deletes), every commit it brings that the repository's refs didn't
// reach, and what its refs say of the branches once it applies.
type Push struct {
	// ID names the push: the Git server asks again with it when it lost the answer.
	ID     uuid.UUID
	RepoID uuid.UUID
	// OrgID is the repository's organization, whose Git data limit holds the push's pack.
	OrgID      uuid.UUID
	PusherID   uuid.UUID
	Transport  Transport
	Updates    []RefUpdate
	Pack       *Pack
	Commits    []Commit
	ReceivedAt time.Time
	// Requirements replace the repository's merge requirements when the push moves the default branch: those of
	// SettingsFile at its new tip, none without one or when the push deletes the branch.
	Requirements []Requirements
	// Changes are the changes of the branches but the default that the push moves to a commit, against the default
	// branch once the push applies; nil when it moves none.
	Changes []Change
	// Facts are every live branch's but the default's once the push applies, when it moves a branch; nil when it moves
	// none.
	Facts []Facts
	// Tips are the branches Facts were counted from: every live branch once the push applies, by name, each with the
	// commit it names; nil when the push moves no branch. Another push recorded since may have moved one.
	Tips map[string]string
	// Brought is what each move of a branch to a commit brings into it; nil when the push moves no branch to one.
	Brought []Brought
	// Bypass is whether the pusher holds repo.bypass, which pushes past merge requirements.
	Bypass bool
	// MayMerge is whether the pusher holds repo.merge. A push to a branch by someone who doesn't turns its auto-merge
	// off: they don't ride on someone else's say-so.
	MayMerge bool
	// AutoMergeVersion is the version of the branch's auto-merge whose merge, for its holder, the push is: it records
	// only while that auto-merge is still on at that version, queued at MergeHead, and then ends it as merged. 0 for any
	// other push.
	AutoMergeVersion int64
	// MergeHead is the branch a merge asked of Cobranch (TransportAPI) merges, at the head it merges: it must be Ready
	// there, whatever its base requires, unless the pusher holds repo.bypass. nil for a client's push.
	MergeHead *Head
	// RestoredBranchID names the archived branch that the branch the push creates brings back, as the same branch:
	// its row lives again, under the name the push creates, at the head it was archived at. uuid.Nil for a push that
	// restores none; a client's push never does.
	RestoredBranchID uuid.UUID
	// Settings are the SettingsFile at each branch tip the push moves a branch to, which the jobs of that tip read, and
	// at the commit of each tag it creates or moves, which that tag's deliveries read.
	Settings []TipSettings
	// Peeled names the commit each tag the push creates or moves names, by ref, through any annotated tags; a tag that
	// names no commit is absent.
	Peeled map[string]string
	// GitDataLimit is the most bytes of active packs the organization may hold once the push's pack is listed, which
	// the store holds the push to in its transaction; 0 for none. Service.Record sets it.
	GitDataLimit int64
	// ArchiveCause is why the branches whose refs the push removes are archived, for a push Cobranch makes by a
	// repository's policy; empty for every other push, whose transport tells (ArchiveCauseOf).
	ArchiveCause ArchiveCause
	// Queue is what the push does for the repository's merge queue, for a push the queue makes; nil for every other
	// push.
	Queue *QueuePush
}

// QueueStep is what a push of the merge queue's does with a candidate
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/merge-queue.mdx).
type QueueStep string

// The steps of a merge queue's push.
const (
	// QueueBuild creates the candidate's hidden branch.
	QueueBuild QueueStep = "build"
	// QueueLand moves the default branch to the candidate and deletes the candidate's hidden branch. A candidate with
	// the same files as the branch's head lands with no hidden branch: its Number is 0.
	QueueLand QueueStep = "land"
	// QueueEnd deletes the candidate's hidden branch: the candidate is dropped or ejected.
	QueueEnd QueueStep = "end"
)

// QueueOutcome is how a candidate's test ended.
type QueueOutcome string

// How a candidate's test ends.
const (
	// QueueLanded is a candidate that the default branch moved to.
	QueueLanded QueueOutcome = "landed"
	// QueueEjected is a candidate whose branch left the queue: auto-merge went off, saying why.
	QueueEjected QueueOutcome = "ejected"
	// QueueDropped is a candidate that no longer holds the default branch's tip or the branch's head. The branch
	// keeps its auto-merge.
	QueueDropped QueueOutcome = "dropped"
)

// QueuePush is what a push of the merge queue's does: one step with one candidate of the queued branch Branch.
type QueuePush struct {
	Step QueueStep
	// Number is the candidate's number in its repository; 0 for a candidate that lands with no hidden branch.
	Number int64
	// Branch is the queued branch, at Head. Base is the default branch's tip that the candidate holds. Commit is the
	// candidate.
	Branch string
	Head   string
	Base   string
	Commit string
	// Timeout is how long a candidate that QueueBuild makes may take.
	Timeout time.Duration
	// Outcome is how QueueEnd ends the candidate. An ejection turns the branch's auto-merge off with Message, naming
	// Annotation, the required annotation that failed, if one did; a holder who may merge no more turns it off too,
	// as HolderGone, with Message.
	Outcome    QueueOutcome
	Message    string
	Annotation string
	HolderGone bool
}

// HiddenPrefix starts the names of the branches only Cobranch writes, such as a merge queue's candidates. Branch
// lists, statuses, archiving and remote mirrors skip them.
const HiddenPrefix = "cobranch/"

// Hidden reports whether the branch of name is one only Cobranch writes, such as a merge queue's candidate.
func Hidden(name string) bool {
	return strings.HasPrefix(name, HiddenPrefix)
}

// CandidateBranch is the name of the hidden branch that holds the merge queue's candidate of number.
func CandidateBranch(number int64) string {
	return HiddenPrefix + "queue/" + strconv.FormatInt(number, 10)
}

// CandidateNumber reads the number of the candidate the hidden branch of name holds: false for any other branch.
func CandidateNumber(name string) (int64, bool) {
	digits, ok := strings.CutPrefix(name, HiddenPrefix+"queue/")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	return n, err == nil && n > 0 && strconv.FormatInt(n, 10) == digits
}

// TipSettings is the SettingsFile at a branch's tip, or at the commit of the tag TagRef names when the push creates or
// moves a tag: its object's name and what it says, as JSON, or why it doesn't parse. A tip without the file has no
// Blob.
type TipSettings struct {
	Branch   string
	TagRef   string
	Blob     string
	Settings []byte
	Error    string
}

// Merges are the branches whose heads the push brings into the default branch when it moves it on from a commit: the
// merges the push worker records. A client's push that creates the default branch merges nothing; a merge asked of
// Cobranch (MergeHead) that creates it merges what it brings, as it would into a default branch that was there.
func (p Push) Merges() []Head {
	for _, u := range p.Updates {
		if u.Name != "refs/heads/"+DefaultBranch || (u.Old == ZeroSHA && p.MergeHead == nil) {
			continue
		}
		for _, b := range p.Brought {
			if b.Branch == DefaultBranch {
				return b.Heads
			}
		}
	}
	return nil
}

// CommitBranches maps each commit the push brings to the branch it brings it to, by name, which the commit's record
// keeps as the branch that brought it, so a line of code leads to the conversation behind it
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "Finding archived
// work"). A move of a branch to a commit brings it the push's commits that it reaches through their parents. A commit
// several moves reach came with the default branch, when that is one of them, since a branch moved with it can't
// change it any more; otherwise with the first of them the push makes. A commit only a tag or a hidden branch reaches
// is absent: Cobranch deletes a hidden branch once it is done with it, and the push that lands a merge queue's candidate
// brings its commit to the default branch.
func (p Push) CommitBranches() map[string]string {
	commits := make(map[string]Commit, len(p.Commits))
	for _, c := range p.Commits {
		commits[c.SHA] = c
	}
	moves := make([]RefUpdate, 0, len(p.Updates))
	for _, u := range p.Updates {
		if name, ok := Branch(u.Name); ok && u.New != ZeroSHA && !Hidden(name) {
			moves = append(moves, u)
		}
	}
	slices.SortStableFunc(moves, func(a, b RefUpdate) int {
		return cmp.Compare(boolRank(a.Name != "refs/heads/"+DefaultBranch), boolRank(b.Name != "refs/heads/"+DefaultBranch))
	})
	branches := make(map[string]string, len(p.Commits))
	for _, u := range moves {
		name, _ := Branch(u.Name)
		for pending := []string{u.New}; len(pending) > 0; {
			sha := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			c, ok := commits[sha]
			if _, taken := branches[sha]; !ok || taken {
				continue
			}
			branches[sha] = name
			pending = append(pending, c.Parents...)
		}
	}
	return branches
}

// boolRank orders false before true.
func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// MovesDefault reports whether the push moves the default branch: creates, moves or deletes it.
func (p Push) MovesDefault() bool {
	for _, u := range p.Updates {
		if u.Name == "refs/heads/"+DefaultBranch {
			return true
		}
	}
	return false
}

// SettingsFile is the path of a repository's settings in its default branch, whose branches key names its branches'
// merge requirements (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-status.mdx,
// "Merge requirements").
const SettingsFile = "cobranch.yaml"

// Requirements are what a merge into a branch needs, as SettingsFile names them under branches: the annotations the
// incoming head must carry, Successful, whether history stays linear, the reviews of the incoming head it needs,
// nil when it requires none, whether every review comment of the incoming branch must be resolved, which it is
// unless the file says otherwise, and whether the incoming branch must be linked to an issue. A branch named there has requirements even when they list nothing.
type Requirements struct {
	Branch        string
	Annotations   []string
	LinearHistory bool
	Reviews       *ReviewRequirements
	// ResolvedThreads is whether a merge waits for every thread a review's comment started in the incoming branch's
	// chat to be resolved.
	ResolvedThreads bool
	// LinkedIssue is whether a merge needs the incoming branch linked to an issue, with either verb.
	LinkedIssue bool
	// MergeQueue is the default branch's merge queue, which every merge into it goes through; nil for another branch.
	// The settings' parser leaves it nil unless the file sets its timeout.
	MergeQueue *MergeQueue
}

// MergeQueue is the default branch's merge queue: branches merge into it only through the queue, which tests each
// with the branch's newest tip merged in, one at a time
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/merge-queue.mdx). Timeout is how long a
// candidate may take.
type MergeQueue struct {
	Timeout time.Duration
}

// The merge queue's timeouts: its default, and the shortest and longest it takes.
const (
	DefaultQueueTimeout = time.Hour
	MinQueueTimeout     = time.Minute
	MaxQueueTimeout     = 24 * time.Hour
)

// ReviewRequirements are the reviews a merge into a branch needs of the incoming head: at least Approvals latest
// reviews approving it, people's, agents' and API keys' besides its author's and its pusher's, and the latest review
// of each person or agent Reviewers names approving it, which counts toward Approvals too. Reviewers are usernames as
// main's /cobranch.yaml writes them, of people or agents.
type ReviewRequirements struct {
	Approvals int
	Reviewers []string
}

// Change is the paths a branch's change against the default branch touches at its tip, from their merge base, which
// the reviewers that take the tip read by. Paths is nil when the change touches more than MaxChangedPaths, or when
// there is no default branch to diff against: a change whose files every reviewer reads.
type Change struct {
	Branch string
	Paths  []string
}

// MaxChangedPaths is the most paths a Change lists.
const MaxChangedPaths = 1000

// MaxApprovals is the most approvals a branch's requirements name.
const MaxApprovals = 10

// MaxRequiredReviewers is the most people and agents a branch's requirements name under reviewers.
const MaxRequiredReviewers = 20

// Facts are what Git's objects say of a live branch against the default branch: how many commits it has that the
// default branch lacks (Ahead), how many the default branch has that it lacks (Behind), and how many of those it has
// are merges (Merges), counted only while the default branch requires linear history; nil otherwise. Without a
// default branch, Ahead counts all of its commits.
type Facts struct {
	Branch string
	Ahead  int
	Behind int
	Merges *int
}

// Head is a branch at a commit.
type Head struct {
	Branch string
	SHA    string
}

// Brought is what a push's move of a branch to a commit brings into it: the other live branches, besides the default,
// whose heads it brings in (Heads), and how many of the commits it adds, merges aside, none of them nor the default
// branch holds (Orphans). A move adds the commits its new tip has and its old one lacked; creating a branch adds those
// the default branch lacks, or, for the default branch itself, all its commits
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-status.mdx, "By a push").
type Brought struct {
	Branch  string
	Heads   []Head
	Orphans int
	// Merges counts the merge commits it adds that the default branch doesn't hold, and Unclean lists those of them none
	// of those branches holds whose tree isn't what Git merges their parents into: a conflict resolved by hand, changes
	// of their own, or more than two parents. Only a move of a branch with merge requirements counts them.
	Merges  int
	Unclean []string
}

// RefusedError is a push that a branch's merge requirements refuse, with what the client sees.
type RefusedError struct {
	Message string
}

func (e *RefusedError) Error() string { return e.Message }

// Answer is what the client learns of its push: accepted, or refused with the reason, which it shows as remote: lines;
// Stale when another push moved a ref first.
type Answer struct {
	Accepted bool
	Message  string
	Stale    bool
}

// The messages a client sees, as the design's table of accepted pushes words them.
const (
	// MessageNotRecorded is a push that the bucket or the database failed.
	MessageNotRecorded = "Cobranch could not record the push; nothing changed, so try again"
	// messageReserved is a ref under cobranch/.
	messageReserved = "Cobranch writes refs under cobranch/ itself"
	// messageDefaultKept is a deletion of the default branch.
	messageDefaultKept = DefaultBranch + " is the branch every other merges into: it is never deleted"
)

// StaleError is a push whose old value of Ref is no longer the ref's: another push moved it first. With During, Ref
// is a branch the push doesn't move, which another push moved while this one was on its way, so the facts it counted
// of the branches no longer hold.
type StaleError struct {
	Ref    string
	During bool
}

func (e *StaleError) Error() string {
	if e.During {
		return fmt.Sprintf("%s moved while Cobranch took your push; nothing changed, so push again", e.Ref)
	}
	return fmt.Sprintf("%s moved since you fetched: fetch, merge or rebase, then push again", e.Ref)
}

// ErrNotFound is a repository that isn't there.
var ErrNotFound = errors.New("not found")

// Refusal returns why Cobranch refuses updates, or "" when it accepts them: only branches and tags, none under
// cobranch/, which only Cobranch writes, each ref once, and never the default branch's deletion, which would archive
// the branch every other merges into. One refused ref refuses the whole push.
func Refusal(updates []RefUpdate) string {
	return refusal(updates, "")
}

// Refusal returns why Cobranch refuses the push, or "" when it accepts it, as the package's Refusal does. A push of the
// merge queue's may also write its own candidate's hidden branch.
func (p Push) Refusal() string {
	own := ""
	if p.Queue != nil && p.Queue.Number > 0 {
		own = "refs/heads/" + CandidateBranch(p.Queue.Number)
	}
	return refusal(p.Updates, own)
}

// refusal returns why Cobranch refuses updates, or "" when it accepts them, allowing own under cobranch/ when it is set.
func refusal(updates []RefUpdate, own string) string {
	seen := map[string]bool{}
	for _, u := range updates {
		switch {
		case u.Name != own && (strings.HasPrefix(u.Name, "refs/heads/cobranch/") || strings.HasPrefix(u.Name, "refs/tags/cobranch/")):
			return messageReserved
		case !strings.HasPrefix(u.Name, "refs/heads/") && !strings.HasPrefix(u.Name, "refs/tags/"):
			return "Cobranch keeps branches and tags only: " + u.Name + " refused"
		case seen[u.Name]:
			return u.Name + " is updated twice"
		case !validSHA(u.Old) || !validSHA(u.New) || u.Old == u.New:
			return u.Name + ": not an update Git sends"
		case u.Name == "refs/heads/"+DefaultBranch && u.New == ZeroSHA:
			return messageDefaultKept
		}
		seen[u.Name] = true
	}
	return ""
}

// validSHA reports whether sha is a SHA-1 object name, in lowercase hex.
func validSHA(sha string) bool {
	if len(sha) != len(ZeroSHA) {
		return false
	}
	for _, c := range sha {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Branch names the branch ref is, and whether it is one.
func Branch(ref string) (string, bool) {
	return strings.CutPrefix(ref, "refs/heads/")
}
