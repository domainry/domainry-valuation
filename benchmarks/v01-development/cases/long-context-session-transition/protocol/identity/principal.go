package identity

type Principal struct {
	WorkspaceID string
	UserID      string
	Roles       []string
}
