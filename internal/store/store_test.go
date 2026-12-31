package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestDeliveryIdempotency(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	dup, err := st.RecordDelivery(ctx, "deliv-1", "issues")
	if err != nil || dup {
		t.Fatalf("first delivery should succeed: dup=%v err=%v", dup, err)
	}
	dup, err = st.RecordDelivery(ctx, "deliv-1", "issues")
	if err != nil || !dup {
		t.Fatalf("second delivery should be duplicate: dup=%v err=%v", dup, err)
	}
}

func TestConcurrencyAndDeadLetter(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	id1, err := st.Enqueue(ctx, Job{Kind: KindIssueCode, Repo: "org/a", IssueNumber: 1, MaxAttempts: 2})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.Enqueue(ctx, Job{Kind: KindIssueCode, Repo: "org/a", IssueNumber: 2, MaxAttempts: 2})
	if err != nil {
		t.Fatal(err)
	}
	id3, err := st.Enqueue(ctx, Job{Kind: KindIssueCode, Repo: "org/b", IssueNumber: 1, MaxAttempts: 2})
	if err != nil {
		t.Fatal(err)
	}

	// Claim 1 from org/a.
	j1, err := st.ClaimNext(ctx, 2, 1)
	if err != nil || j1 == nil || j1.ID != id1 {
		t.Fatalf("expected job %d, got %+v err=%v", id1, j1, err)
	}
	// Per-repo limit=1 should skip org/a #2 and claim org/b #1.
	j2, err := st.ClaimNext(ctx, 2, 1)
	if err != nil || j2 == nil || j2.ID != id3 {
		t.Fatalf("expected job %d (org/b), got %+v err=%v", id3, j2, err)
	}
	// Global limit=2 reached -> nil.
	j3, err := st.ClaimNext(ctx, 2, 1)
	if err != nil || j3 != nil {
		t.Fatalf("expected nil at global limit, got %+v err=%v", j3, err)
	}

	// Fail j1 twice -> dead_letter.
	dl, err := st.Fail(ctx, j1.ID, "boom 1", time.Millisecond)
	if err != nil || dl {
		t.Fatalf("first fail should requeue: dl=%v err=%v", dl, err)
	}
	time.Sleep(5 * time.Millisecond)
	j1Retry, err := st.ClaimNext(ctx, 2, 1)
	if err != nil || j1Retry == nil || j1Retry.ID != j1.ID {
		t.Fatalf("expected retry of %d, got %+v err=%v", j1.ID, j1Retry, err)
	}
	dl, err = st.Fail(ctx, j1.ID, "boom 2", time.Millisecond)
	if err != nil || !dl {
		t.Fatalf("second fail should dead-letter: dl=%v err=%v", dl, err)
	}

	// RetryDeadLetter puts it back in queued.
	if err := st.RetryDeadLetter(ctx, j1.ID); err != nil {
		t.Fatal(err)
	}
	active, err := st.HasActiveIssueJob(ctx, "org/a", 1)
	if err != nil || !active {
		t.Fatalf("expected active job after retry: active=%v err=%v", active, err)
	}
}
