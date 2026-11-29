package audit

type Event struct {
	ID      string
	Kind    string
	Payload []byte
}
