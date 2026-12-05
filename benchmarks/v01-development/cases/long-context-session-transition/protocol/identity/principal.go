package identity

type Principal struct {
	TenantID string
	UserID   string
	Roles    []string
}
