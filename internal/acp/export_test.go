package acp

func (c *Client) Err() error { return c.peer.Err() }
