package task

// Transfer freezes the candidate, target tip and final commit together.
// Code is the reviewed tree. Tree includes changes on the target branch.
type Transfer struct {
	Branch, From, Head, Code, Tree, End string
}

func (p Transfer) NeedsCheck() bool { return p.Code != p.Tree }

// The intent precedes the ref update. Restart can therefore distinguish
// an already applied commit from a plan which still needs validation.
type Delivery struct {
	Folder, Backup string `json:",omitempty"`
	Transfer
	Page    int
	Request string
	Status  string
	Problem string `json:",omitempty"`
	Confirm bool   `json:",omitempty"`
}

const (
	Integrating = "integrating"
	Reviewed    = "reviewed"
	Refused     = "refused"
	Applying    = "applying"
	Applied     = "applied"
)
