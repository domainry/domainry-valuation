package routing

type Route struct {
	ID       string
	Tenant   string
	Region   string
	Priority int
	Enabled  bool
}
