// SPDX-License-Identifier: BSD-3-Clause

package hcihost

import "tinygo.org/x/bluetooth/hci"

const (
	linkCtl     = hci.OGFLinkCtl << hci.OGFCommandPos
	policy      = hci.OGFLinkPolicy << hci.OGFCommandPos
	hostCtl     = hci.OGFHostCtl << hci.OGFCommandPos
	statusParam = hci.OGFStatusParam << hci.OGFCommandPos

	opInquiry                  = linkCtl | hci.OCFInquiry
	opCreateConnection         = linkCtl | hci.OCFCreateConn
	opDisconnect               = linkCtl | hci.OCFDisconnect
	opAcceptConnection         = linkCtl | hci.OCFAcceptConnRequest
	opRejectConnection         = linkCtl | hci.OCFRejectConnRequest
	opRemoteNameRequest        = linkCtl | hci.OCFRemoteNameRequest
	opLinkKeyReply             = linkCtl | hci.OCFLinkKeyReply
	opLinkKeyNegativeReply     = linkCtl | hci.OCFLinkKeyNegativeReply
	opPINCodeReply             = linkCtl | hci.OCFPINCodeReply
	opPINCodeNegativeReply     = linkCtl | hci.OCFPINCodeNegativeReply
	opAuthenticationRequest    = linkCtl | hci.OCFAuthenticationRequested
	opSetConnectionEncrypt     = linkCtl | hci.OCFSetConnEncryption
	opIOCapabilityReply        = linkCtl | hci.OCFIOCapabilityReply
	opUserConfirmationReply    = linkCtl | hci.OCFUserConfirmReply
	opUserConfirmationNeg      = linkCtl | hci.OCFUserConfirmNegativeReply
	opIOCapabilityNegReply     = linkCtl | hci.OCFIOCapabilityNegativeReply
	opSniffMode                = policy | hci.OCFSniffMode
	opExitSniffMode            = policy | hci.OCFExitSniffMode
	opSwitchRole               = policy | hci.OCFSwitchRole
	opWriteLinkPolicy          = policy | hci.OCFWriteLinkPolicy
	opWriteDefaultLinkPolicy   = policy | hci.OCFWriteDefaultLinkPolicy
	opWriteLocalName           = hostCtl | hci.OCFWriteLocalName
	opWritePageTimeout         = hostCtl | hci.OCFWritePageTimeout
	opWriteScanEnable          = hostCtl | hci.OCFWriteScanEnable
	opWriteInquiryScanActivity = hostCtl | hci.OCFWriteInquiryScanActivity
	opWriteClassOfDevice       = hostCtl | hci.OCFWriteClassOfDevice
	opWriteLinkSupervision     = hostCtl | hci.OCFWriteLinkSupervisionTimeout
	opSetAFHClassification     = hostCtl | hci.OCFSetAFHChannelClassification
	opWriteInquiryScanType     = hostCtl | hci.OCFWriteInquiryScanType
	opWriteInquiryMode         = hostCtl | hci.OCFWriteInquiryMode
	opWriteExtendedInquiry     = hostCtl | hci.OCFWriteExtendedInquiryResponse
	opWriteSimplePairingMode   = hostCtl | hci.OCFWriteSimplePairingMode
	opReadRSSI                 = statusParam | hci.OCFReadRSSI
)
