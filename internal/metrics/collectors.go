// SPDX-FileCopyrightText: SAP SE or an SAP affiliate company and IronCore contributors
// SPDX-License-Identifier: Apache-2.0

// Package metrics provides Prometheus collectors that expose the state of the
// operator's CRD resources as gauges for fleet-wide observability.
package metrics

import (
	"context"
	"time"

	baseboardv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/baseboard/v1alpha1"
	systemv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/system/v1alpha1"
	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"
	"github.com/prometheus/client_golang/prometheus"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var (
	biosVersionDesc = prometheus.NewDesc(
		"metal_maintenance_biosversion_info",
		"State of BIOS firmware upgrade resources.",
		[]string{"name", "server", "manufacturer", "model", "desired_version", "observed_version", "state"},
		nil,
	)
	bmcVersionDesc = prometheus.NewDesc(
		"metal_maintenance_bmcversion_info",
		"State of BMC firmware upgrade resources.",
		[]string{"name", "bmc", "manufacturer", "model", "desired_version", "observed_version", "state"},
		nil,
	)
	biosSettingsDesc = prometheus.NewDesc(
		"metal_maintenance_biossettings_info",
		"State of BIOSSettings resources.",
		[]string{"name", "server", "state"},
		nil,
	)
	bmcSettingsDesc = prometheus.NewDesc(
		"metal_maintenance_bmcsettings_info",
		"State of BMCSettings resources.",
		[]string{"name", "bmc", "state"},
		nil,
	)
)

func stateLabel(s string) string {
	if s == "" {
		return "Unknown"
	}
	return s
}

// FirmwareStateCollector implements prometheus.Collector for BIOSVersion and BMCVersion resources.
type FirmwareStateCollector struct {
	client client.Client
}

// NewFirmwareStateCollector creates and registers a FirmwareStateCollector with the given Prometheus registerer.
func NewFirmwareStateCollector(c client.Client, reg prometheus.Registerer) error {
	return reg.Register(&FirmwareStateCollector{client: c})
}

func (v *FirmwareStateCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- biosVersionDesc
	ch <- bmcVersionDesc
}

func (v *FirmwareStateCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var biosvList systemv1alpha1.BIOSVersionList
	if err := v.client.List(ctx, &biosvList); err != nil {
		ch <- prometheus.NewInvalidMetric(biosVersionDesc, err)
	} else {
		coveredServers := make(map[string]struct{}, len(biosvList.Items))
		for i := range biosvList.Items {
			bv := &biosvList.Items[i]
			if bv.Spec.ServerRef == nil {
				continue
			}
			serverName := bv.Spec.ServerRef.Name
			coveredServers[serverName] = struct{}{}
			var srv metalv1alpha1.Server
			observedVersion := ""
			if getErr := v.client.Get(ctx, client.ObjectKey{Name: serverName}, &srv); getErr == nil {
				observedVersion = srv.Status.BIOSVersion
			} else if !apierrors.IsNotFound(getErr) {
				continue
			}
			m, metricErr := prometheus.NewConstMetric(biosVersionDesc, prometheus.GaugeValue, 1,
				bv.Name, serverName, srv.Status.Manufacturer, srv.Status.Model, bv.Spec.Version, observedVersion, stateLabel(string(bv.Status.State)))
			if metricErr != nil {
				ch <- prometheus.NewInvalidMetric(biosVersionDesc, metricErr)
				continue
			}
			ch <- m
		}

		var allServers metalv1alpha1.ServerList
		if err := v.client.List(ctx, &allServers); err != nil {
			ch <- prometheus.NewInvalidMetric(biosVersionDesc, err)
		} else {
			for i := range allServers.Items {
				srv := &allServers.Items[i]
				if _, ok := coveredServers[srv.Name]; ok {
					continue
				}
				m, metricErr := prometheus.NewConstMetric(biosVersionDesc, prometheus.GaugeValue, 1,
					"", srv.Name, srv.Status.Manufacturer, srv.Status.Model, "NotDefined", srv.Status.BIOSVersion, "NotDefined")
				if metricErr != nil {
					ch <- prometheus.NewInvalidMetric(biosVersionDesc, metricErr)
					continue
				}
				ch <- m
			}
		}
	}

	var bmcvList baseboardv1alpha1.BMCVersionList
	if err := v.client.List(ctx, &bmcvList); err != nil {
		ch <- prometheus.NewInvalidMetric(bmcVersionDesc, err)
	} else {
		coveredBMCs := make(map[string]struct{}, len(bmcvList.Items))
		for i := range bmcvList.Items {
			bv := &bmcvList.Items[i]
			if bv.Spec.BMCRef == nil {
				continue
			}
			bmcName := bv.Spec.BMCRef.Name
			coveredBMCs[bmcName] = struct{}{}
			var bmc metalv1alpha1.BMC
			observedVersion := ""
			if getErr := v.client.Get(ctx, client.ObjectKey{Name: bmcName}, &bmc); getErr == nil {
				observedVersion = bmc.Status.FirmwareVersion
			} else if !apierrors.IsNotFound(getErr) {
				continue
			}
			m, metricErr := prometheus.NewConstMetric(bmcVersionDesc, prometheus.GaugeValue, 1,
				bv.Name, bmcName, bmc.Status.Manufacturer, bmc.Status.Model, bv.Spec.Version, observedVersion, stateLabel(string(bv.Status.State)))
			if metricErr != nil {
				ch <- prometheus.NewInvalidMetric(bmcVersionDesc, metricErr)
				continue
			}
			ch <- m
		}

		var allBMCs metalv1alpha1.BMCList
		if err := v.client.List(ctx, &allBMCs); err != nil {
			ch <- prometheus.NewInvalidMetric(bmcVersionDesc, err)
		} else {
			for i := range allBMCs.Items {
				bmc := &allBMCs.Items[i]
				if _, ok := coveredBMCs[bmc.Name]; ok {
					continue
				}
				m, metricErr := prometheus.NewConstMetric(bmcVersionDesc, prometheus.GaugeValue, 1,
					"", bmc.Name, bmc.Status.Manufacturer, bmc.Status.Model, "NotDefined", bmc.Status.FirmwareVersion, "NotDefined")
				if metricErr != nil {
					ch <- prometheus.NewInvalidMetric(bmcVersionDesc, metricErr)
					continue
				}
				ch <- m
			}
		}
	}
}

// SettingsStateCollector implements prometheus.Collector for BIOSSettings and BMCSettings resources.
type SettingsStateCollector struct {
	client client.Client
}

// NewSettingsStateCollector creates and registers a SettingsStateCollector with the given Prometheus registerer.
func NewSettingsStateCollector(c client.Client, reg prometheus.Registerer) error {
	return reg.Register(&SettingsStateCollector{client: c})
}

func (s *SettingsStateCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- biosSettingsDesc
	ch <- bmcSettingsDesc
}

func (s *SettingsStateCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var biossList systemv1alpha1.BIOSSettingsList
	if err := s.client.List(ctx, &biossList); err != nil {
		ch <- prometheus.NewInvalidMetric(biosSettingsDesc, err)
	} else {
		for i := range biossList.Items {
			bs := &biossList.Items[i]
			if bs.Spec.ServerRef == nil {
				continue
			}
			m, metricErr := prometheus.NewConstMetric(biosSettingsDesc, prometheus.GaugeValue, 1,
				bs.Name, bs.Spec.ServerRef.Name, stateLabel(string(bs.Status.State)))
			if metricErr != nil {
				ch <- prometheus.NewInvalidMetric(biosSettingsDesc, metricErr)
				continue
			}
			ch <- m
		}
	}

	var bmcsList baseboardv1alpha1.BMCSettingsList
	if err := s.client.List(ctx, &bmcsList); err != nil {
		ch <- prometheus.NewInvalidMetric(bmcSettingsDesc, err)
	} else {
		for i := range bmcsList.Items {
			bs := &bmcsList.Items[i]
			if bs.Spec.BMCRef == nil {
				continue
			}
			m, metricErr := prometheus.NewConstMetric(bmcSettingsDesc, prometheus.GaugeValue, 1,
				bs.Name, bs.Spec.BMCRef.Name, stateLabel(string(bs.Status.State)))
			if metricErr != nil {
				ch <- prometheus.NewInvalidMetric(bmcSettingsDesc, metricErr)
				continue
			}
			ch <- m
		}
	}
}
