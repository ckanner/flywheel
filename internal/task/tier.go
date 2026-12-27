package task

// Wire fixtures use the abstract gate's fresh session. Native sessions
// can only use a distinct tier frozen in the approved client record.
func (c Client) AtTop() bool {
	return c.Native && (c.NextModel == "" || c.NextEffort == "" || c.NextModel == c.Model && c.NextEffort == c.Effort)
}
func (c Client) Stronger() Client {
	if c.Native && !c.AtTop() {
		c.Model, c.Effort = c.NextModel, c.NextEffort
	}
	c.NextModel, c.NextEffort = "", ""
	return c
}
