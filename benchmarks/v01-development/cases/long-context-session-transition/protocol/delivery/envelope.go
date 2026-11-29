package delivery

type Envelope struct {
	Destination string
	ContentType string
	Body        []byte
}
