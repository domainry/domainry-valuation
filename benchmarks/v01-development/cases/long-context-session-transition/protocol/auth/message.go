package auth

type Request struct {
	Subject string
	Scopes  []string
}

type Decision struct {
	Allowed bool
	Reason  string
}
