package store

// JoinQueueFullError reports the wait measured by the admission transaction.
type JoinQueueFullError struct {
	RetryAfter int
}

func (*JoinQueueFullError) Error() string { return ErrJoinFull.Error() }
func (*JoinQueueFullError) Unwrap() error { return ErrJoinFull }
