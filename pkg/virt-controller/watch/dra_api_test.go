/*
 * This file is part of the KubeVirt project
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 *
 * Copyright The KubeVirt Authors.
 *
 */

package watch

import (
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	fakediscovery "k8s.io/client-go/discovery/fake"
	k8stesting "k8s.io/client-go/testing"

	v1 "kubevirt.io/api/core/v1"
	"kubevirt.io/client-go/kubecli"

	"kubevirt.io/kubevirt/pkg/testutils"
	"kubevirt.io/kubevirt/pkg/virt-config/featuregate"
)

func newFakeDiscoveryClient(groupVersions ...string) *fakediscovery.FakeDiscovery {
	resources := make([]*metav1.APIResourceList, 0, len(groupVersions))
	for _, gv := range groupVersions {
		resources = append(resources, &metav1.APIResourceList{GroupVersion: gv})
	}
	return &fakediscovery.FakeDiscovery{Fake: &k8stesting.Fake{Resources: resources}}
}

var _ = Describe("resource.k8s.io/v1 discovery", func() {
	DescribeTable("should report whether the cluster serves resource.k8s.io/v1",
		func(groupVersions []string, expected bool) {
			client := kubecli.NewMockKubevirtClient(gomock.NewController(GinkgoT()))
			client.EXPECT().DiscoveryClient().Return(newFakeDiscoveryClient(groupVersions...))

			served, err := isResourceV1Served(client)
			Expect(err).ToNot(HaveOccurred())
			Expect(served).To(Equal(expected))
		},
		Entry("Kubernetes 1.34+", []string{"v1", "resource.k8s.io/v1", "resource.k8s.io/v1beta2"}, true),
		Entry("Kubernetes 1.33", []string{"v1", "resource.k8s.io/v1beta1", "resource.k8s.io/v1beta2"}, false),
		Entry("no DRA API at all", []string{"v1", "apps/v1"}, false),
	)

	It("should return the discovery error", func() {
		discovery := newFakeDiscoveryClient()
		discovery.PrependReactor("get", "resource", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("connection refused")
		})
		client := kubecli.NewMockKubevirtClient(gomock.NewController(GinkgoT()))
		client.EXPECT().DiscoveryClient().Return(discovery)

		_, err := isResourceV1Served(client)
		Expect(err).To(MatchError("connection refused"))
	})
})

var _ = Describe("DRA integration watch", func() {
	// GPUsWithDRA and HostDevicesWithDRA are beta and on by default, so turning DRA off takes disabling them.
	draGatesOn := &v1.DeveloperConfiguration{FeatureGates: []string{featuregate.HostDevicesWithDRAGate}}
	draGatesOff := &v1.DeveloperConfiguration{DisabledFeatureGates: []string{featuregate.GPUsWithDRAGate, featuregate.HostDevicesWithDRAGate}}

	newApp := func(developerConfig *v1.DeveloperConfiguration, isDRAEnabled bool, discovery *fakediscovery.FakeDiscovery) *VirtControllerApp {
		client := kubecli.NewMockKubevirtClient(gomock.NewController(GinkgoT()))
		client.EXPECT().DiscoveryClient().Return(discovery).AnyTimes()
		clusterConfig, _, _ := testutils.NewFakeClusterConfigUsingKVConfig(&v1.KubeVirtConfiguration{
			DeveloperConfiguration: developerConfig,
		})
		return &VirtControllerApp{
			clientSet:     client,
			clusterConfig: clusterConfig,
			isDRAEnabled:  isDRAEnabled,
			reInitChan:    make(chan string, 10),
		}
	}

	DescribeTable("should re-initialize virt-controller only when the DRA integration changes",
		func(developerConfig *v1.DeveloperConfiguration, isDRAEnabled bool, discovery *fakediscovery.FakeDiscovery, expectReInit bool) {
			app := newApp(developerConfig, isDRAEnabled, discovery)

			stopCh := make(chan struct{})
			defer close(stopCh)
			go app.watchDRAIntegration(stopCh)

			if expectReInit {
				Eventually(app.reInitChan).WithTimeout(time.Second).Should(Receive())
			} else {
				Consistently(app.reInitChan).WithTimeout(time.Second).ShouldNot(Receive())
			}
		},
		Entry("when Kubernetes starts serving resource.k8s.io/v1",
			draGatesOn, false, newFakeDiscoveryClient("v1", "resource.k8s.io/v1"), true),
		Entry("when Kubernetes stops serving resource.k8s.io/v1",
			draGatesOn, true, newFakeDiscoveryClient("v1", "resource.k8s.io/v1beta1"), true),
		Entry("not when resource.k8s.io/v1 is still served",
			draGatesOn, true, newFakeDiscoveryClient("v1", "resource.k8s.io/v1"), false),
		Entry("not when resource.k8s.io/v1 is still not served",
			draGatesOn, false, newFakeDiscoveryClient("v1", "resource.k8s.io/v1beta1"), false),
		Entry("not when no DRA feature gate is enabled",
			draGatesOff, false, newFakeDiscoveryClient("v1", "resource.k8s.io/v1"), false),
	)

	It("should keep the DRA integration as is when discovery fails", func() {
		discovery := newFakeDiscoveryClient()
		discovery.PrependReactor("get", "resource", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("connection refused")
		})
		app := newApp(draGatesOn, true, discovery)

		stopCh := make(chan struct{})
		defer close(stopCh)
		go app.watchDRAIntegration(stopCh)

		Consistently(app.reInitChan).WithTimeout(time.Second).ShouldNot(Receive())
	})
})
