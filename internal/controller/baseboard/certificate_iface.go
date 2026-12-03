// SPDX-FileCopyrightText: SAP SE or an SAP affiliate company and IronCore contributors
// SPDX-License-Identifier: Apache-2.0

package baseboard

// This file defines a local copy of the CertificateManager interface and its
// supporting types. It mirrors the interface being added to
// github.com/ironcore-dev/metal-operator/bmc in the companion PR
// (ironcore-dev/metal-operator#1240).
//
// TODO: once that PR merges and a new metal-operator version is tagged, remove
// this file and replace all references to the local types with the upstream
// bmc.CertificateManager, bmc.CSRParameters, and bmc.CertificateInfo.

import "context"

// certificateManager mirrors bmc.CertificateManager from metal-operator.
type certificateManager interface {
	GenerateCSR(ctx context.Context, params csrParameters) ([]byte, error)
	ReplaceCertificate(ctx context.Context, certificate, privateKey string) error
	GetCertificateInfo(ctx context.Context) (*certificateInfo, error)
}

// csrParameters mirrors bmc.CSRParameters from metal-operator.
type csrParameters struct {
	CommonName         string
	AlternativeNames   []string
	Organization       string
	OrganizationalUnit string
	City               string
	State              string
	Country            string
	KeyPairAlgorithm   string
	KeyBitLength       int
}

// certificateInfo mirrors bmc.CertificateInfo from metal-operator.
type certificateInfo struct {
	Subject      string
	Issuer       string
	ValidFrom    string
	ValidUntil   string
	SerialNumber string
}
