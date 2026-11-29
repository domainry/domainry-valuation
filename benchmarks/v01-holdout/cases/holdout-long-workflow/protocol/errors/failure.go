package errors

type Failure struct {
	Code, Message string
	Retryable     bool
}
