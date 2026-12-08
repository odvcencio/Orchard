package database

import "context"

// LineageCompleteMarker is a sentinel stable_id written to entity_versions ONLY
// after every entity version for a commit has been persisted (including commits
// with zero entities), preventing interrupted indexing from looking complete.
const LineageCompleteMarker = "__lineage_complete__"

type expectedJobAttemptKey struct{}

// WithExpectedJobAttempt attaches the worker's claimed attempt generation to ctx
// so CompleteIndexingJob and RequeueIndexingJob reject stale/reclaimed workers.
func WithExpectedJobAttempt(ctx context.Context, attempt int) context.Context {
	if attempt <= 0 {
		return ctx
	}
	return context.WithValue(ctx, expectedJobAttemptKey{}, attempt)
}

// ExpectedJobAttemptFromContext returns the fenced attempt number if set.
func ExpectedJobAttemptFromContext(ctx context.Context) (int, bool) {
	v, ok := ctx.Value(expectedJobAttemptKey{}).(int)
	return v, ok && v > 0
}
