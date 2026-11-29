package leases

type Lease struct {
	Owner     string
	Fence     int64
	ExpiresAt int64
}
