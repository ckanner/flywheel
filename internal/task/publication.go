package task

// Only an explicit page action may create an intent. A worker losing
// contact never means that the remote write was rolled back.
type Publication struct {
	Issue string `json:",omitempty"`
	Transfer
	Page                                      int
	Op, Request, Order, Instance, Origin, Ref string
	Pushed                                    bool   `json:",omitempty"`
	URL                                       string `json:",omitempty"`
	Pending                                   bool   `json:",omitempty"`
	Problem                                   string `json:",omitempty"`
}
