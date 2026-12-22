package graphql

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

// attentionNeeds are the needs as the API names them.
var attentionNeeds = map[code.Need]AttentionNeed{code.NeedFix: AttentionNeedFix, code.NeedReview: AttentionNeedReview,
	code.NeedMerge: AttentionNeedMerge, code.NeedWatch: AttentionNeedWatch}

// attentionBranches is list as the API shows it, each branch of its repository of obj, which its issue and
// environments resolve from.
func attentionBranches(ctx context.Context, obj *Organization, list []code.Attention) ([]*AttentionBranch, error) {
	orgID, err := parseID(ctx, obj.ID, "organization")
	if err != nil {
		return nil, err
	}
	return mapAll(list, func(a code.Attention) *AttentionBranch {
		b := branch(a.Branch)
		b.orgID, b.repoID = orgID, a.RepoID
		return &AttentionBranch{Repository: a.Repo, Branch: b, Need: attentionNeeds[a.Need]}
	}), nil
}

// pageCursor reads where a page starts from the previous page's nextCursor: the microseconds since the epoch of the
// entry it starts before, then a dot and its ID; the zero time and ID without one, for the newest. Activity and
// archived branches page so.
func pageCursor(ctx context.Context, after *string) (time.Time, uuid.UUID, error) {
	if after == nil {
		return time.Time{}, uuid.Nil, nil
	}
	invalid := refuse(ctx, badUserInput, "cursor.invalid", "start from the cursor the previous page's nextCursor names")
	at, id, ok := strings.Cut(*after, ".")
	if !ok {
		return time.Time{}, uuid.Nil, invalid
	}
	micros, err := strconv.ParseInt(at, 10, 64)
	if err != nil || micros < 1 {
		return time.Time{}, uuid.Nil, invalid
	}
	parsedID, err := uuid.Parse(id)
	if err != nil {
		return time.Time{}, uuid.Nil, invalid
	}
	return time.UnixMicro(micros), parsedID, nil
}

// nextCursor is the cursor pageCursor reads of the entry of that time and ID.
func nextCursor(at time.Time, id uuid.UUID) *string {
	next := strconv.FormatInt(at.UnixMicro(), 10) + "." + id.String()
	return &next
}

// activityPage is page as the API shows it.
func activityPage(page code.ActivityPage) *ActivityPage {
	out := &ActivityPage{Activity: mapAll(page.Activity, activity)}
	if page.Next != (code.ActivityCursor{}) {
		out.NextCursor = nextCursor(page.Next.At, page.Next.ID)
	}
	return out
}

// activity is x as the API shows it, with only what its kind names.
func activity(x code.Activity) *Activity {
	out := &Activity{ID: x.ID.String(), At: x.At.UTC(), Kind: ActivityKind(strings.ToUpper(string(x.Kind))), Repository: x.Repo,
		Actor: &Actor{ID: x.Actor.ID.String(), DisplayName: x.Actor.DisplayName, Username: optional(x.Actor.Username),
			Kind: x.Actor.Kind}, App: appOf(x.Actor.App)}
	switch x.Kind {
	case code.ActivityPushed, code.ActivityMerged:
		out.Refs = mapAll(x.Refs, func(u git.RefUpdate) *RefUpdate { return &RefUpdate{Name: u.Name, OldSha: u.Old, NewSha: u.New} })
		out.Commits = &x.CommitCount
		if x.RestoredBranchID != uuid.Nil {
			id := x.RestoredBranchID.String()
			out.RestoredBranchID = &id
		}
		if x.Kind == code.ActivityMerged {
			out.MergedHeads = mapAll(x.MergedHeads, func(h git.Head) *MergedHead { return &MergedHead{Branch: h.Branch, Sha: h.SHA} })
		}
	case code.ActivityReviewed:
		state := reviewStates[x.Review]
		out.Sha, out.ReviewState = &x.SHA, &state
		if x.Branch != "" {
			out.Branch = &x.Branch
		}
	case code.ActivityBranchDeleted:
		out.Sha, out.Branch = &x.SHA, &x.Branch
	case code.ActivityDelivered:
		out.Sha = nonEmpty(x.SHA)
		d := x.Delivery
		out.Delivery = &ActivityDelivery{Number: int(d.Number), Kind: DeliveryKind(strings.ToUpper(string(d.Kind))), EnvironmentBranch: nonEmpty(d.Environment),
			Tag:   nonEmpty(d.Tag),
			State: DeliveryState(strings.ToUpper(string(d.State)))}
	case code.ActivityMirrorDrifted, code.ActivityMirrorFailed:
		out.Mirror = activityMirror(x)
	case code.ActivityCreated:
	}
	return out
}

// activityMirror is what x says of its mirror as the API shows it: a drift its count and how the sync that found it
// ended, a failure its reason.
func activityMirror(x code.Activity) *ActivityMirror {
	out := &ActivityMirror{URL: x.Mirror.URL}
	if x.Kind == code.ActivityMirrorDrifted {
		result := MirrorSyncResult(strings.ToUpper(string(x.Mirror.SyncResult)))
		out.DriftedRefCount, out.SyncResult = &x.Mirror.DriftedRefCount, &result
	} else {
		out.Reason = &x.Mirror.Reason
	}
	return out
}
