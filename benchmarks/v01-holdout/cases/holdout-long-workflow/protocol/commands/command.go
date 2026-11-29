package commands

type Command struct {
	ID, Kind string
	Payload  []byte
}
