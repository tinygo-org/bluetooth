//go:build hci || ninafw || cyw43439 || espradio || arduino_uno_r4_wifi

package bluetooth

import "tinygo.org/x/bluetooth/hci"

// EnablePairing makes the adapter accept Just Works pairing and bonding from a
// connected central. Call it after Enable and before a central connects.
// Without it, the adapter rejects pairing with "pairing not supported".
//
// Only IOCapsNone without MITM is supported, and StaticPasskey must be empty.
// The adapter keeps one bond in RAM, so a central must pair again after a
// reset. Pairing with a new central replaces the bond.
func (a *Adapter) EnablePairing(params PairingParams) error {
	if params.IOCapabilities != IOCapsNone || params.MITM || params.StaticPasskey != "" {
		return errNotSupported
	}

	if err := a.hci.EnablePairing(params.LESC, true); err != nil {
		return err
	}

	a.pairingCompleteHandler = params.PairingCompleteHandler

	return nil
}

// RemoveBond forgets the bonded central and disconnects it if it is
// connected. The next central to connect can pair again.
func (a *Adapter) RemoveBond() error {
	a.devicesMu.Lock()
	var handles []uint16
	for _, d := range a.connectedDevices {
		handles = append(handles, d.handle)
	}
	a.devicesMu.Unlock()

	bonded := handles[:0]
	for _, h := range handles {
		if a.hci.Bonded(h) {
			bonded = append(bonded, h)
		}
	}
	a.hci.RemoveBond()

	for _, h := range bonded {
		if err := a.hci.Disconnect(h); err != nil {
			return err
		}
	}

	return nil
}

// RequestPairing sends a Security Request to the central, which then pairs or
// encrypts the link with its bond. The central can ignore the request. Call
// EnablePairing first.
func (d Device) RequestPairing() error {
	return d.adapter.hci.RequestPairing(d.handle)
}

// EnterPasskey is not supported on HCI, which has Just Works pairing only.
func (d Device) EnterPasskey(passkey string) error {
	return errNotSupported
}

// ConfirmPasskey is not supported on HCI, which has Just Works pairing only.
func (d Device) ConfirmPasskey(match bool) error {
	return errNotSupported
}

// handleSecurityEvents does the slow pairing work and gives pairing results
// to the callback goroutine.
func (a *Adapter) handleSecurityEvents() {
	if err := a.hci.ProcessSecurity(); err != nil && debug {
		println("error processing security:", err.Error())
	}

	a.deliverSecurityEvents()
}

// deliverSecurityEvents gives the queued pairing results to the callback
// goroutine.
func (a *Adapter) deliverSecurityEvents() {
	for {
		ev := a.hci.NextSecurityEvent()
		if ev == nil {
			return
		}

		if ev.Kind != hci.SecurityPairingComplete || a.pairingCompleteHandler == nil {
			continue
		}

		var err error
		if ev.Reason != 0 {
			err = PairingError(ev.Reason)
		}

		d := a.findConnection(ev.Handle)
		if d.deviceInternal == nil {
			d = a.newDevice(Address{}, ev.Handle)
		}

		a.queuePairingCallback(d, err)
	}
}
