package hci

// BR/EDR commands and events. See Core v5.4 Vol 4 Part E sections 7.1, 7.2,
// 7.3 and 7.7.
const (
	OGFLinkPolicy = 0x02

	// OGFLinkCtl
	OCFInquiry                   = 0x0001
	OCFInquiryCancel             = 0x0002
	OCFCreateConn                = 0x0005
	OCFAcceptConnRequest         = 0x0009
	OCFRejectConnRequest         = 0x000a
	OCFLinkKeyReply              = 0x000b
	OCFLinkKeyNegativeReply      = 0x000c
	OCFPINCodeReply              = 0x000d
	OCFPINCodeNegativeReply      = 0x000e
	OCFAuthenticationRequested   = 0x0011
	OCFSetConnEncryption         = 0x0013
	OCFRemoteNameRequest         = 0x0019
	OCFIOCapabilityReply         = 0x002b
	OCFUserConfirmReply          = 0x002c
	OCFUserConfirmNegativeReply  = 0x002d
	OCFIOCapabilityNegativeReply = 0x0034

	// OGFLinkPolicy
	OCFSniffMode              = 0x0003
	OCFExitSniffMode          = 0x0004
	OCFSwitchRole             = 0x000b
	OCFWriteLinkPolicy        = 0x000d
	OCFWriteDefaultLinkPolicy = 0x000f

	// OGFHostCtl
	OCFWriteLocalName               = 0x0013
	OCFWritePageTimeout             = 0x0018
	OCFWriteScanEnable              = 0x001a
	OCFWriteInquiryScanActivity     = 0x001e
	OCFWriteClassOfDevice           = 0x0024
	OCFHostBufferSize               = 0x0033
	OCFWriteLinkSupervisionTimeout  = 0x0037
	OCFSetAFHChannelClassification  = 0x003f
	OCFWriteInquiryScanType         = 0x0043
	OCFWriteInquiryMode             = 0x0045
	OCFWriteExtendedInquiryResponse = 0x0052
	OCFWriteSimplePairingMode       = 0x0056

	EventInquiryComplete         = 0x01
	EventInquiryResult           = 0x02
	EventConnComplete            = 0x03
	EventConnRequest             = 0x04
	EventAuthComplete            = 0x06
	EventRemoteNameComplete      = 0x07
	EventRoleChange              = 0x12
	EventModeChange              = 0x14
	EventPINCodeRequest          = 0x16
	EventLinkKeyRequest          = 0x17
	EventLinkKeyNotification     = 0x18
	EventInquiryResultRSSI       = 0x22
	EventExtendedInquiryResult   = 0x2f
	EventIOCapabilityRequest     = 0x31
	EventIOCapabilityResponse    = 0x32
	EventUserConfirmationRequest = 0x33
	EventSimplePairingComplete   = 0x36
)

// linkTypeACL is the link type of an ACL connection in a Connection Complete
// event. See Core v5.4 Vol 4 Part E section 7.7.3.
const linkTypeACL = 0x01

// noHandle is outside the range of connection handles, which is 0x000 to
// 0xEFF. See Core v5.4 Vol 4 Part E section 5.4.2.
const noHandle = 0xffff
