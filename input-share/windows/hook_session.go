package main

// Preparing a newly authenticated session cannot replay local input accumulated
// while no peer was present. Both native and test backends use these methods.
func (h *MouseHook) SetSessionActive(on bool) {
	h.observing.Store(false)
	for {
		select {
		case <-h.events:
		default:
			h.overflow.Store(false)
			h.observing.Store(on)
			return
		}
	}
}
func (k *KeyboardHook) PrepareSession() {
	for {
		select {
		case <-k.events:
		default:
			for {
				select {
				case <-k.emergency:
				default:
					k.overflow.Store(false)
					return
				}
			}
		}
	}
}
