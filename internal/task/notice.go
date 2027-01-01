package task

// Notice identifies a single reason to wait. It carries no message body,
// account identifier, credential or recipient address.
type Notice struct {
	Topic, Version string
	Since          int
	Time           int64
	Status, Target string
	Tries          int
}
