// SPDX-FileCopyrightText: 2026 SAP SE or an SAP affiliate company and Project Persephone contributors
//
// SPDX-License-Identifier: Apache-2.0

package internalsecret

import (
	"context"

	gardenercorev1beta1 "github.com/gardener/gardener/pkg/apis/core/v1beta1"
	"github.com/gardener/gardener/pkg/client/kubernetes"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/sap-cloud-infrastructure/persephone/internal/constants"
)

var _ = Describe("Reconciler secretOwnsClusterServiceUser()", func() {
	var (
		ctx        context.Context
		fakeClient client.Client
		rec        *Reconciler
		shoot      *gardenercorev1beta1.Shoot
		secret     *gardenercorev1beta1.InternalSecret
	)

	BeforeEach(func() {
		ctx = context.Background()
		fakeClient = fake.NewClientBuilder().WithScheme(kubernetes.GardenScheme).Build()
		rec = &Reconciler{Client: fakeClient}

		shoot = &gardenercorev1beta1.Shoot{Name: "test-shoot", Namespace: "garden-test"}
		secret = &gardenercorev1beta1.InternalSecret{
			Name:      "credentials-v1",
			Namespace: "garden-test",
			Labels:    map[string]string{constants.LabelKeyShootName: "test-shoot"},
		}
	})

	It("should return true when the InternalSecret is the newest one for the Shoot", func() {
		Expect(fakeClient.Create(ctx, secret)).To(Succeed())

		owns, err := rec.secretOwnsClusterServiceUser(ctx, secret, shoot)
		Expect(err).NotTo(HaveOccurred())
		Expect(owns).To(BeTrue())
	})

	It("should return an error when no InternalSecret is found for the Shoot", func() {
		owns, err := rec.secretOwnsClusterServiceUser(ctx, secret, shoot)
		Expect(err).To(MatchError(ContainSubstring("no InternalSecrets found for Shoot")))
		Expect(owns).To(BeFalse())
	})
})
