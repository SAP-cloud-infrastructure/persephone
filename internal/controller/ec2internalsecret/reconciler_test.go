// SPDX-FileCopyrightText: 2026 SAP SE or an SAP affiliate company and Project Persephone contributors
//
// SPDX-License-Identifier: Apache-2.0

package ec2internalsecret

import (
	"context"
	"fmt"
	"time"

	gardenercorev1beta1 "github.com/gardener/gardener/pkg/apis/core/v1beta1"
	"github.com/gardener/gardener/pkg/client/kubernetes"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	"github.com/sap-cloud-infrastructure/persephone/internal/constants"
)

// ec2Op is a test double for OpenStack EC2 operations.
type ec2Op struct {
	ensureAccessKey string
	ensureSecretKey string
	ensureErr       error
	deletedKeys     []string
	deleteErr       error
}

func (f *ec2Op) EnsureEC2Credential(_ context.Context) (string, string, error) {
	return f.ensureAccessKey, f.ensureSecretKey, f.ensureErr
}

func (f *ec2Op) DeleteEC2Credential(_ context.Context, accessKey string) error {
	f.deletedKeys = append(f.deletedKeys, accessKey)
	return f.deleteErr
}

// ec2Secret builds a minimal EC2 InternalSecret for testing.
func ec2Secret(name, namespace, shootName string, createdAt time.Time, expiresAt time.Time) *gardenercorev1beta1.InternalSecret {
	s := &gardenercorev1beta1.InternalSecret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels: map[string]string{
				constants.LabelKeyShootName:            shootName,
				constants.LabelKeyEC2Credentials:       "true",
				constants.LabelKeyOpenStackRegion:      "eu-de-1",
				constants.LabelKeyOpenStackProjectID:   "proj-id",
				constants.LabelKeyOpenStackDomainID:    "dom-id",
				constants.LabelKeyOpenStackDomainName:  "dom-name",
				constants.LabelKeyOpenStackProjectName: "proj-name",
			},
			Annotations: map[string]string{
				constants.AnnotationKeyExpiresAt: expiresAt.UTC().Format(time.RFC3339),
			},
			CreationTimestamp: metav1.NewTime(createdAt),
			Finalizers:        []string{FinalizerName},
		},
		Data: map[string][]byte{
			constants.EC2AccessKey: []byte("access-key-1"),
			constants.EC2SecretKey: []byte("secret-key-1"),
		},
	}
	return s
}

func fakeCreateEvent(obj client.Object) event.TypedCreateEvent[client.Object] {
	return event.TypedCreateEvent[client.Object]{Object: obj}
}

var _ = Describe("InternalSecretPredicate", func() {
	var r Reconciler

	It("matches EC2 InternalSecrets", func() {
		obj := &gardenercorev1beta1.InternalSecret{
			ObjectMeta: metav1.ObjectMeta{
				Labels: map[string]string{constants.LabelKeyEC2Credentials: "true"},
			},
		}
		p := r.InternalSecretPredicate()
		Expect(p.Create(fakeCreateEvent(obj))).To(BeTrue())
	})

	It("does not match app-cred InternalSecrets", func() {
		obj := &gardenercorev1beta1.InternalSecret{
			ObjectMeta: metav1.ObjectMeta{
				Labels: map[string]string{constants.LabelKeyShootName: "my-shoot"},
			},
		}
		p := r.InternalSecretPredicate()
		Expect(p.Create(fakeCreateEvent(obj))).To(BeFalse())
	})

	It("does not match unlabelled objects", func() {
		obj := &gardenercorev1beta1.InternalSecret{}
		p := r.InternalSecretPredicate()
		Expect(p.Create(fakeCreateEvent(obj))).To(BeFalse())
	})
})

var _ = Describe("reconcile()", func() {
	var (
		ctx        context.Context
		fakeClient client.Client
		fakeClock  *testing.FakeClock
		rec        *Reconciler
		shoot      *gardenercorev1beta1.Shoot
	)

	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	BeforeEach(func() {
		ctx = context.Background()
		fakeClient = fake.NewClientBuilder().WithScheme(kubernetes.GardenScheme).Build()
		fakeClock = testing.NewFakeClock(now)
		rec = &Reconciler{Client: fakeClient, Clock: fakeClock, LandscapeName: "test-landscape"}
		shoot = &gardenercorev1beta1.Shoot{
			ObjectMeta: metav1.ObjectMeta{Name: "my-shoot", Namespace: "garden-test"},
		}
		Expect(fakeClient.Create(ctx, shoot)).To(Succeed())
	})

	It("adds finalizer and requeues before renew time", func() {
		created := now.Add(-10 * time.Minute)
		expiresAt := created.Add(constants.EC2CredentialsValidity)
		s := ec2Secret("ec2-1", "garden-test", "my-shoot", created, expiresAt)
		s.Finalizers = nil
		Expect(fakeClient.Create(ctx, s)).To(Succeed())

		result, err := rec.reconcile(ctx, GinkgoLogr, s, shoot)

		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(BeNumerically(">", 0))
		current := &gardenercorev1beta1.InternalSecret{}
		Expect(fakeClient.Get(ctx, client.ObjectKeyFromObject(s), current)).To(Succeed())
		Expect(current.Finalizers).To(ContainElement(FinalizerName))
	})

	It("requeues until renew time when secret is fresh", func() {
		created := now.Add(-10 * time.Minute)
		expiresAt := created.Add(constants.EC2CredentialsValidity)
		renewTime := expiresAt.Add(-time.Duration(RotationThreshold * float64(constants.EC2CredentialsValidity)))

		s := ec2Secret("ec2-1", "garden-test", "my-shoot", created, expiresAt)
		Expect(fakeClient.Create(ctx, s)).To(Succeed())

		result, err := rec.reconcile(ctx, GinkgoLogr, s, shoot)

		Expect(err).NotTo(HaveOccurred())
		expectedRequeue := renewTime.Sub(now)
		Expect(result.RequeueAfter).To(BeNumerically("~", expectedRequeue, time.Second))
	})

	It("returns error for unparseable expires-at annotation", func() {
		created := now.Add(-10 * time.Minute)
		s := ec2Secret("ec2-1", "garden-test", "my-shoot", created, now)
		s.Annotations[constants.AnnotationKeyExpiresAt] = "not-a-timestamp"
		Expect(fakeClient.Create(ctx, s)).To(Succeed())

		_, err := rec.reconcile(ctx, GinkgoLogr, s, shoot)

		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("failed to parse"))
	})

	It("falls back to CreationTimestamp when expires-at annotation is absent", func() {
		created := now.Add(-10 * time.Minute)
		s := ec2Secret("ec2-1", "garden-test", "my-shoot", created, now)
		delete(s.Annotations, constants.AnnotationKeyExpiresAt)
		Expect(fakeClient.Create(ctx, s)).To(Succeed())

		// Without annotation, expiresAt = created + EC2CredentialsValidity (far future).
		// renewTime = expiresAt - 50% validity, also far future → should requeue.
		result, err := rec.reconcile(ctx, GinkgoLogr, s, shoot)

		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(BeNumerically(">", 0))
	})

	It("does not create a new secret when a newer one already exists", func() {
		created := now.Add(-constants.EC2CredentialsValidity)
		expiresAt := created.Add(constants.EC2CredentialsValidity) // = now → expired
		renewTime := expiresAt.Add(-time.Duration(RotationThreshold * float64(constants.EC2CredentialsValidity)))

		old := ec2Secret("ec2-old", "garden-test", "my-shoot", created, expiresAt)
		Expect(fakeClient.Create(ctx, old)).To(Succeed())

		newer := ec2Secret("ec2-new", "garden-test", "my-shoot", renewTime.Add(time.Minute), expiresAt.Add(constants.EC2CredentialsValidity))
		Expect(fakeClient.Create(ctx, newer)).To(Succeed())

		op := &ec2Op{}
		rec.ec2Ops = func(_ context.Context, _ *Reconciler, secret *gardenercorev1beta1.InternalSecret, _ *gardenercorev1beta1.Shoot) (ec2Operations, error) {
			return op, nil
		}

		_, err := rec.reconcile(ctx, GinkgoLogr, old, shoot)

		Expect(err).NotTo(HaveOccurred())
		Expect(op.ensureAccessKey).To(BeEmpty(), "EnsureEC2Credential should not have been called")
	})

	It("deletes expired secret", func() {
		created := now.Add(-constants.EC2CredentialsValidity - time.Minute)
		expiresAt := created.Add(constants.EC2CredentialsValidity) // before now

		s := ec2Secret("ec2-1", "garden-test", "my-shoot", created, expiresAt)
		Expect(fakeClient.Create(ctx, s)).To(Succeed())

		op := &ec2Op{}
		rec.ec2Ops = func(_ context.Context, _ *Reconciler, secret *gardenercorev1beta1.InternalSecret, _ *gardenercorev1beta1.Shoot) (ec2Operations, error) {
			return op, nil
		}

		_, err := rec.reconcile(ctx, GinkgoLogr, s, shoot)

		Expect(err).NotTo(HaveOccurred())
		current := &gardenercorev1beta1.InternalSecret{}
		Expect(fakeClient.Get(ctx, client.ObjectKeyFromObject(s), current)).To(Succeed())
		Expect(current.DeletionTimestamp).NotTo(BeNil())
	})

	It("creates new secret when past renew time and no newer exists", func() {
		created := now.Add(-constants.EC2CredentialsValidity)
		expiresAt := created.Add(constants.EC2CredentialsValidity) // = now
		s := ec2Secret("ec2-1", "garden-test", "my-shoot", created, expiresAt)
		Expect(fakeClient.Create(ctx, s)).To(Succeed())

		op := &ec2Op{ensureAccessKey: "new-access", ensureSecretKey: "new-secret"}
		rec.ec2Ops = func(_ context.Context, _ *Reconciler, secret *gardenercorev1beta1.InternalSecret, _ *gardenercorev1beta1.Shoot) (ec2Operations, error) {
			return op, nil
		}

		_, err := rec.reconcile(ctx, GinkgoLogr, s, shoot)

		Expect(err).NotTo(HaveOccurred())
		list := &gardenercorev1beta1.InternalSecretList{}
		Expect(fakeClient.List(ctx, list, client.InNamespace("garden-test"),
			client.MatchingLabels{constants.LabelKeyEC2Credentials: "true"})).To(Succeed())
		Expect(list.Items).To(HaveLen(2))
	})
})

var _ = Describe("delete()", func() {
	var (
		ctx        context.Context
		fakeClient client.Client
		fakeClock  *testing.FakeClock
		rec        *Reconciler
		shoot      *gardenercorev1beta1.Shoot
	)

	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	BeforeEach(func() {
		ctx = context.Background()
		fakeClient = fake.NewClientBuilder().WithScheme(kubernetes.GardenScheme).Build()
		fakeClock = testing.NewFakeClock(now)
		rec = &Reconciler{Client: fakeClient, Clock: fakeClock, LandscapeName: "test-landscape"}
		shoot = &gardenercorev1beta1.Shoot{
			ObjectMeta: metav1.ObjectMeta{Name: "my-shoot", Namespace: "garden-test"},
		}
		Expect(fakeClient.Create(ctx, shoot)).To(Succeed())
	})

	It("removes finalizer only when last EC2 secret for existing shoot", func() {
		s := ec2Secret("ec2-1", "garden-test", "my-shoot", now.Add(-time.Hour), now.Add(constants.EC2CredentialsValidity-time.Hour))
		Expect(fakeClient.Create(ctx, s)).To(Succeed())

		op := &ec2Op{}
		rec.ec2Ops = func(_ context.Context, _ *Reconciler, secret *gardenercorev1beta1.InternalSecret, _ *gardenercorev1beta1.Shoot) (ec2Operations, error) {
			return op, nil
		}

		_, err := rec.delete(ctx, GinkgoLogr, s, shoot)

		Expect(err).NotTo(HaveOccurred())
		Expect(op.deletedKeys).To(BeEmpty(), "EC2 credential should not be deleted when it is the last one for an existing shoot")
		current := &gardenercorev1beta1.InternalSecret{}
		Expect(fakeClient.Get(ctx, client.ObjectKeyFromObject(s), current)).To(Succeed())
		Expect(current.Finalizers).NotTo(ContainElement(FinalizerName))
	})

	It("deletes EC2 credential when a newer one exists", func() {
		old := ec2Secret("ec2-old", "garden-test", "my-shoot", now.Add(-2*time.Hour), now.Add(constants.EC2CredentialsValidity-2*time.Hour))
		Expect(fakeClient.Create(ctx, old)).To(Succeed())
		newer := ec2Secret("ec2-new", "garden-test", "my-shoot", now.Add(-time.Hour), now.Add(constants.EC2CredentialsValidity-time.Hour))
		Expect(fakeClient.Create(ctx, newer)).To(Succeed())

		op := &ec2Op{}
		rec.ec2Ops = func(_ context.Context, _ *Reconciler, secret *gardenercorev1beta1.InternalSecret, _ *gardenercorev1beta1.Shoot) (ec2Operations, error) {
			return op, nil
		}

		_, err := rec.delete(ctx, GinkgoLogr, old, shoot)

		Expect(err).NotTo(HaveOccurred())
		Expect(op.deletedKeys).To(ConsistOf("access-key-1"))
	})

	It("deletes EC2 credential when shoot is gone", func() {
		Expect(fakeClient.Delete(ctx, shoot)).To(Succeed())
		s := ec2Secret("ec2-1", "garden-test", "my-shoot", now.Add(-time.Hour), now.Add(constants.EC2CredentialsValidity-time.Hour))
		Expect(fakeClient.Create(ctx, s)).To(Succeed())

		op := &ec2Op{}
		rec.ec2Ops = func(_ context.Context, _ *Reconciler, secret *gardenercorev1beta1.InternalSecret, _ *gardenercorev1beta1.Shoot) (ec2Operations, error) {
			return op, nil
		}

		gonShoot := &gardenercorev1beta1.Shoot{ObjectMeta: metav1.ObjectMeta{Name: "my-shoot", Namespace: "garden-test"}}
		_, err := rec.delete(ctx, GinkgoLogr, s, gonShoot)

		Expect(err).NotTo(HaveOccurred())
		Expect(op.deletedKeys).To(ConsistOf("access-key-1"))
	})

	It("returns error when EC2 credential deletion fails", func() {
		old := ec2Secret("ec2-old", "garden-test", "my-shoot", now.Add(-2*time.Hour), now.Add(constants.EC2CredentialsValidity-2*time.Hour))
		Expect(fakeClient.Create(ctx, old)).To(Succeed())
		newer := ec2Secret("ec2-new", "garden-test", "my-shoot", now.Add(-time.Hour), now.Add(constants.EC2CredentialsValidity-time.Hour))
		Expect(fakeClient.Create(ctx, newer)).To(Succeed())

		op := &ec2Op{deleteErr: fmt.Errorf("openstack unavailable")}
		rec.ec2Ops = func(_ context.Context, _ *Reconciler, secret *gardenercorev1beta1.InternalSecret, _ *gardenercorev1beta1.Shoot) (ec2Operations, error) {
			return op, nil
		}

		_, err := rec.delete(ctx, GinkgoLogr, old, shoot)

		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("openstack unavailable"))
	})
})

var _ = Describe("isOnlyEC2InternalSecretForShoot()", func() {
	var (
		ctx        context.Context
		fakeClient client.Client
		rec        *Reconciler
		shoot      *gardenercorev1beta1.Shoot
	)

	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	BeforeEach(func() {
		ctx = context.Background()
		fakeClient = fake.NewClientBuilder().WithScheme(kubernetes.GardenScheme).Build()
		rec = &Reconciler{Client: fakeClient}
		shoot = &gardenercorev1beta1.Shoot{ObjectMeta: metav1.ObjectMeta{Name: "my-shoot", Namespace: "garden-test"}}
	})

	It("returns true when only one EC2 secret exists", func() {
		s := ec2Secret("ec2-1", "garden-test", "my-shoot", now, now.Add(constants.EC2CredentialsValidity))
		Expect(fakeClient.Create(ctx, s)).To(Succeed())

		only, err := rec.isOnlyEC2InternalSecretForShoot(ctx, s, shoot)
		Expect(err).NotTo(HaveOccurred())
		Expect(only).To(BeTrue())
	})

	It("returns false when another EC2 secret exists", func() {
		s1 := ec2Secret("ec2-1", "garden-test", "my-shoot", now, now.Add(constants.EC2CredentialsValidity))
		s2 := ec2Secret("ec2-2", "garden-test", "my-shoot", now.Add(time.Minute), now.Add(constants.EC2CredentialsValidity+time.Minute))
		Expect(fakeClient.Create(ctx, s1)).To(Succeed())
		Expect(fakeClient.Create(ctx, s2)).To(Succeed())

		only, err := rec.isOnlyEC2InternalSecretForShoot(ctx, s1, shoot)
		Expect(err).NotTo(HaveOccurred())
		Expect(only).To(BeFalse())
	})
})
