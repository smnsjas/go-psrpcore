package runspace

// SetSecurityEventCallback sets the callback for security events.
// This allows the consumer (e.g., go-psrp client) to receive and log
// security-relevant events from the protocol layer.
func (p *Pool) SetSecurityEventCallback(callback SecurityEventCallback) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.securityCallback = callback
}

func notifySessionLifecycle(cb SecurityEventCallback, subtype, outcome string, details map[string]any) {
	if cb == nil {
		return
	}
	if details == nil {
		details = make(map[string]any, 2)
	}
	details["subtype"] = subtype
	details["outcome"] = outcome
	cb("session_lifecycle", details)
}
