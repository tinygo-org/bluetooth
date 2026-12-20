// SPDX-License-Identifier: BSD-3-Clause

package sim

import "tinygo.org/x/bluetooth/hci"

const (
	linkCtl   = hci.OGFLinkCtl << hci.OGFCommandPos
	policy    = hci.OGFLinkPolicy << hci.OGFCommandPos
	hostCtl   = hci.OGFHostCtl << hci.OGFCommandPos
	infoParam = hci.OGFInfoParam << hci.OGFCommandPos
	statParam = hci.OGFStatusParam << hci.OGFCommandPos

	opInquiry                  = linkCtl | hci.OCFInquiry
	opInquiryCancel            = linkCtl | hci.OCFInquiryCancel
	opCreateConnection         = linkCtl | hci.OCFCreateConn
	opDisconnect               = linkCtl | hci.OCFDisconnect
	opAcceptConnection         = linkCtl | hci.OCFAcceptConnRequest
	opRejectConnection         = linkCtl | hci.OCFRejectConnRequest
	opLinkKeyReply             = linkCtl | hci.OCFLinkKeyReply
	opLinkKeyNegativeReply     = linkCtl | hci.OCFLinkKeyNegativeReply
	opPINCodeReply             = linkCtl | hci.OCFPINCodeReply
	opPINCodeNegativeReply     = linkCtl | hci.OCFPINCodeNegativeReply
	opAuthenticationRequest    = linkCtl | hci.OCFAuthenticationRequested
	opSetConnectionEncrypt     = linkCtl | hci.OCFSetConnEncryption
	opRemoteNameRequest        = linkCtl | hci.OCFRemoteNameRequest
	opIOCapabilityReply        = linkCtl | hci.OCFIOCapabilityReply
	opUserConfirmationReply    = linkCtl | hci.OCFUserConfirmReply
	opUserConfirmationNeg      = linkCtl | hci.OCFUserConfirmNegativeReply
	opIOCapabilityNegReply     = linkCtl | hci.OCFIOCapabilityNegativeReply
	opSniffMode                = policy | hci.OCFSniffMode
	opExitSniffMode            = policy | hci.OCFExitSniffMode
	opSwitchRole               = policy | hci.OCFSwitchRole
	opWriteLinkPolicy          = policy | hci.OCFWriteLinkPolicy
	opWriteDefaultLinkPolicy   = policy | hci.OCFWriteDefaultLinkPolicy
	opSetEventMask             = hostCtl | hci.OCFSetEventMask
	opReset                    = hostCtl | hci.OCFReset
	opWriteLocalName           = hostCtl | hci.OCFWriteLocalName
	opWritePageTimeout         = hostCtl | hci.OCFWritePageTimeout
	opWriteScanEnable          = hostCtl | hci.OCFWriteScanEnable
	opWriteInquiryScanActivity = hostCtl | hci.OCFWriteInquiryScanActivity
	opWriteClassOfDevice       = hostCtl | hci.OCFWriteClassOfDevice
	opHostBufferSize           = hostCtl | hci.OCFHostBufferSize
	opWriteLinkSupervision     = hostCtl | hci.OCFWriteLinkSupervisionTimeout
	opWriteInquiryScanType     = hostCtl | hci.OCFWriteInquiryScanType
	opWriteInquiryMode         = hostCtl | hci.OCFWriteInquiryMode
	opWriteExtendedInquiry     = hostCtl | hci.OCFWriteExtendedInquiryResponse
	opWriteSimplePairingMode   = hostCtl | hci.OCFWriteSimplePairingMode
	opSetAFHClassification     = hostCtl | hci.OCFSetAFHChannelClassification
	opReadLocalVersion         = infoParam | hci.OCFReadLocalVersion
	opReadBufferSize           = infoParam | hci.OCFReadBufferSize
	opReadBDAddr               = infoParam | hci.OCFReadBDAddr
	opReadRSSI                 = statParam | hci.OCFReadRSSI
)
