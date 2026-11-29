package jobs

type Job struct {
	ID       string
	Priority int
	Payload  []byte
}
