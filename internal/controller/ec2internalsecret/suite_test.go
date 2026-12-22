// SPDX-FileCopyrightText: 2026 SAP SE or an SAP affiliate company and Project Persephone contributors
//
// SPDX-License-Identifier: Apache-2.0

package ec2internalsecret

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestEC2InternalSecretController(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "EC2 InternalSecret Controller Suite")
}
