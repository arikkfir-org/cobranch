package code_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/repos"
)

// settleCase is a candidate as it stands, and what Settle should decide of it.
type settleCase struct {
	name string
	in   code.CandidateStanding
	want code.Settlement
}

// annotated is ci/build, then ci/test, at statuses.
func annotated(statuses ...code.AnnotationStatus) []code.Annotation {
	names := []string{"ci/build", "ci/test"}
	var out []code.Annotation
	for i, s := range statuses {
		out = append(out, code.Annotation{Name: names[i], Status: s})
	}
	return out
}

// completed is annotations, the last of them completed at at and the others a minute before.
func completed(annotations []code.Annotation, at time.Time) []code.Annotation {
	for i := range annotations {
		completedAt := at.Add(-time.Duration(len(annotations)-1-i) * time.Minute)
		annotations[i].CompletedAt = &completedAt
	}
	return annotations
}

// standing is candidate #17 of feature/x, queued at version 3 of its auto-merge and timing out an hour after it was
// built, as it stands a minute after, first in the queue at its base, with nothing running on it and ci/build and
// ci/test required; once change changed it.
func standing(change func(s *code.CandidateStanding)) code.CandidateStanding {
	branchID := uuid.MustParse("00000000-0000-7000-8000-000000000017")
	s := code.CandidateStanding{MainTip: sha(5), Required: []string{"ci/build", "ci/test"}, CheckedAt: now.Add(time.Minute),
		Candidate: code.Candidate{Number: 17, BranchID: branchID, Branch: "feature/x", Head: sha(6), AutoMergeVersion: 3, Base: sha(5), Commit: sha(7),
			Since: now, TimeoutAt: now.Add(time.Hour)},
		Front: &code.QueuedBranch{BranchID: branchID, Branch: "feature/x", Head: sha(6), Version: 3, Position: 1}}
	if change != nil {
		change(&s)
	}
	return s
}

// settleCases are the standings Settle decides between.
func settleCases() []settleCase {
	return []settleCase{
		{name: "annotations still running", in: standing(func(s *code.CandidateStanding) {
			s.Annotations = annotated(code.AnnotationSuccessful, code.AnnotationInProgress)
		}), want: code.Settlement{Action: code.QueueWait}},
		{name: "no annotations yet", in: standing(nil), want: code.Settlement{Action: code.QueueWait}},
		{name: "every required annotation successful", in: standing(func(s *code.CandidateStanding) {
			s.Annotations = annotated(code.AnnotationSuccessful, code.AnnotationSuccessful)
		}), want: code.Settlement{Action: code.QueueLand}},
		{name: "main requires no annotation", in: standing(func(s *code.CandidateStanding) { s.Required = nil }), want: code.Settlement{Action: code.QueueLand}},
		{name: "a required annotation failed", in: standing(func(s *code.CandidateStanding) {
			s.Annotations = annotated(code.AnnotationInProgress, code.AnnotationFailed)
		}), want: code.Settlement{Action: code.QueueEject, Annotation: "ci/test", Message: "ci/test failed on candidate #17"}},
		{name: "an annotation nothing requires failed", in: standing(func(s *code.CandidateStanding) {
			s.Required = []string{"ci/build"}
			s.Annotations = annotated(code.AnnotationSuccessful, code.AnnotationFailed)
		}), want: code.Settlement{Action: code.QueueEject, Annotation: "ci/test", Message: "ci/test failed on candidate #17"}},
		{name: "every required annotation successful while another run goes on", in: standing(func(s *code.CandidateStanding) {
			s.Busy, s.Annotations = true, annotated(code.AnnotationSuccessful, code.AnnotationSuccessful)
		}), want: code.Settlement{Action: code.QueueWait}},
		{name: "main requires no annotation while a delivery goes on", in: standing(func(s *code.CandidateStanding) { s.Busy, s.Required = true, nil }),
			want: code.Settlement{Action: code.QueueWait}},
		{name: "a required annotation failed while another run goes on", in: standing(func(s *code.CandidateStanding) {
			s.Busy, s.Annotations = true, annotated(code.AnnotationSuccessful, code.AnnotationFailed)
		}), want: code.Settlement{Action: code.QueueEject, Annotation: "ci/test", Message: "ci/test failed on candidate #17"}},
		{name: "the timeout passed while a run nothing requires goes on", in: standing(func(s *code.CandidateStanding) {
			s.Busy, s.CheckedAt = true, now.Add(time.Hour)
			s.Annotations = completed(annotated(code.AnnotationSuccessful, code.AnnotationSuccessful), now.Add(10*time.Minute))
		}), want: code.Settlement{Action: code.QueueEject, Message: "candidate #17 ran past the queue's timeout, 1h"}},
		{name: "the timeout passed", in: standing(func(s *code.CandidateStanding) {
			s.Annotations, s.CheckedAt = annotated(code.AnnotationSuccessful, code.AnnotationInProgress), now.Add(time.Hour)
		}), want: code.Settlement{Action: code.QueueEject, Message: "candidate #17 ran past the queue's timeout, 1h"}},
		{name: "passed before the timeout and looked at after it", in: standing(func(s *code.CandidateStanding) {
			s.Annotations, s.CheckedAt = completed(annotated(code.AnnotationSuccessful, code.AnnotationSuccessful), now.Add(50*time.Minute)), now.Add(2*time.Hour)
		}), want: code.Settlement{Action: code.QueueLand}},
		{name: "passed only after the timeout", in: standing(func(s *code.CandidateStanding) {
			s.Annotations, s.CheckedAt = completed(annotated(code.AnnotationSuccessful, code.AnnotationSuccessful), now.Add(70*time.Minute)), now.Add(2*time.Hour)
		}), want: code.Settlement{Action: code.QueueEject, Message: "candidate #17 ran past the queue's timeout, 1h"}},
		{name: "a failure before the timeout ejects for the failure", in: standing(func(s *code.CandidateStanding) {
			s.Annotations, s.CheckedAt = annotated(code.AnnotationFailed), now.Add(2*time.Hour)
		}), want: code.Settlement{Action: code.QueueEject, Annotation: "ci/build", Message: "ci/build failed on candidate #17"}},
		{name: "the branch left the queue", in: standing(func(s *code.CandidateStanding) { s.Front = nil }),
			want: code.Settlement{Action: code.QueueDrop, Message: "feature/x is no longer first in the queue at 0000000"}},
		{name: "the branch moved", in: standing(func(s *code.CandidateStanding) { s.Front.Head = sha(8) }), want: code.Settlement{Action: code.QueueDrop, Message: "feature/x is no longer first in the queue at 0000000"}},
		{name: "the auto-merge changed", in: standing(func(s *code.CandidateStanding) { s.Front.Version = 4 }), want: code.Settlement{Action: code.QueueDrop, Message: "feature/x is no longer first in the queue at 0000000"}},
		{name: "main moved", in: standing(func(s *code.CandidateStanding) {
			s.MainTip, s.Annotations = sha(9), annotated(code.AnnotationSuccessful, code.AnnotationSuccessful)
		}), want: code.Settlement{Action: code.QueueDrop, Message: "main moved on from 0000000"}},
	}
}

func TestSettle(t *testing.T) {
	tests := settleCases()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := code.Settle(tt.in); got != tt.want {
				t.Errorf("Settle() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestServiceMergeQueue(t *testing.T) {
	queue := &code.MergeQueue{Branches: []code.QueuedBranch{{Branch: "feature/x", Head: sha(6), Holder: code.Principal{DisplayName: "Max"}, QueuedAt: now,
		Position: 1}}, Candidate: &code.QueueCandidate{Number: 3, Branch: "cobranch/queue/3", Queued: "feature/x", Head: sha(6), Commit: sha(7), Base: sha(5)}}
	empty := code.MergeQueue{Branches: []code.QueuedBranch{}}
	tests := []struct {
		name    string
		viewer  func(f *fixture) code.Viewer
		public  bool
		queue   *code.MergeQueue
		want    code.MergeQueue
		wantErr error
	}{
		{name: "a reader reads the queue", viewer: func(f *fixture) code.Viewer { return f.max }, queue: queue, want: *queue},
		{name: "a queue no branch joined is empty", viewer: func(f *fixture) code.Viewer { return f.max }, want: empty},
		{name: "a visitor reads no auto-merge", viewer: func(f *fixture) code.Viewer { return f.nia }, public: true, queue: queue, want: empty},
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *fixture) code.Viewer { return f.nia }, queue: queue,
			wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture()
			if tt.public {
				f = publicFixture()
			}
			if tt.queue != nil {
				f.store.Queues = map[uuid.UUID]*code.MergeQueue{f.repo: tt.queue}
			}
			got, err := f.service.MergeQueue(t.Context(), tt.viewer(f), f.repo)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("MergeQueue() error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && !reflect.DeepEqual(got, tt.want) {
				t.Errorf("MergeQueue() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
