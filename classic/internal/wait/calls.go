package wait

// Call is a request that waits for its answer.
type Call struct {
	C chan []byte
	T Timer
	// B holds the answer. The reader copies it here, since its own buffer is reused.
	B []byte
}

// Calls holds the requests in flight by their 4 bit transaction label, and
// keeps finished ones for use again. The caller must lock around it.
type Calls struct {
	label [16]*Call
	free  []*Call
}

// Add puts a request at label and returns it.
func (c *Calls) Add(label byte) *Call {
	var x *Call
	if n := len(c.free); n > 0 {
		x = c.free[n-1]
		c.free = c.free[:n-1]
	} else {
		x = &Call{C: make(chan []byte, 1)}
	}
	c.label[label&0x0F] = x
	return x
}

// At returns the request at label, or nil.
func (c *Calls) At(label byte) *Call { return c.label[label&0x0F] }

// Take removes the request at label and returns it, or nil.
func (c *Calls) Take(label byte) *Call {
	x := c.label[label&0x0F]
	c.label[label&0x0F] = nil
	return x
}

// Put keeps x for use again. Only put a request that no one can still answer.
func (c *Calls) Put(x *Call) {
	select {
	case <-x.C:
	default:
	}
	c.free = append(c.free, x)
}
