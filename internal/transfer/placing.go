package transfer

// OnPlace sets what runs right before a finished copy takes its name at the
// destination, so the owner can record that from then on what is there is its own.
// An error stops the move, with nothing at the destination.
func (j *Job) OnPlace(fn func() error) {
	if j == nil {
		return
	}
	j.mu.Lock()
	j.onPlace = fn
	j.mu.Unlock()
}

// Placing is called by the copy, see OnPlace.
func (j *Job) Placing() error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	fn := j.onPlace
	j.mu.Unlock()
	if fn == nil {
		return nil
	}
	return fn()
}
