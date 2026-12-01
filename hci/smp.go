package hci

// Security Manager Protocol codes. See Core v5.4 Vol 3 Part H section 3.3.
const (
	smpPairingRequest  = 0x01
	smpPairingFailed   = 0x05
	smpSecurityRequest = 0x0b

	smpReasonPairingNotSupported = 0x05
)

// handleSMP rejects pairing, since this stack does not support it yet. See
// Core v5.4 Vol 3 Part H section 3.5.5.
func (h *HCI) handleSMP(handle uint16, buf []byte) error {
	if len(buf) == 0 {
		return nil
	}

	switch buf[0] {
	case smpPairingRequest, smpSecurityRequest:
		return h.SendACLPacket(handle, CIDSecurity, []byte{smpPairingFailed, smpReasonPairingNotSupported})
	}

	return nil
}
