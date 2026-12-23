// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package gcp

import (
	"testing"
	"time"
)

func TestGCPComputeInstanceMapping(t *testing.T) {
	t.Parallel()

	// the unquoted lastStart template renders a timestamp, parsed again as YAML into a time.Time
	lastStart := time.Date(2026, time.October, 26, 21, 12, 10, 0, time.FixedZone("", -7*60*60))

	assertGCPMapping(t, "computeinstances", "compute.googleapis.com/Instance", "computeinstances", map[string]gcpRenderCase{
		"running instance": {
			fixture:            "instance-running.yaml",
			expectedIdentifier: "example-project-my-vm",
			expectedTitle:      "my-vm",
			expectedSpec: map[string]any{
				"name":                              "my-vm",
				"description":                       "Runs the batch jobs: nightly #1",
				"cpuPlatform":                       "Intel Broadwell",
				"location":                          "europe-west1-b",
				"status":                            "running",
				"deletionProtection":                true,
				"integrityMonitoringEnabled":        true,
				"secureBootEnabled":                 false,
				"vtpmEnabled":                       true,
				"confidentialInstanceConfigEnabled": false,
				"lastStart":                         lastStart,
				"machineType":                       "e2-medium",
				"disks": []any{map[string]any{
					"autoDelete": true, "boot": true, "deviceName": "my-vm", "diskSizeGb": "50",
					"mode": "READ_WRITE", "type": "PERSISTENT",
				}},
				"instanceIPs": []any{"10.0.0.5"},
				"network": []any{map[string]any{
					"name":       "nic0",
					"network":    "https://www.googleapis.com/compute/v1/projects/example-project/global/networks/my-network",
					"networkIP":  "10.0.0.5",
					"subnetwork": "https://www.googleapis.com/compute/v1/projects/example-project/regions/europe-west1/subnetworks/my-subnet",
				}},
				"tags":   []any{"http-server"},
				"labels": map[string]any{"owner": "platform"},
			},
		},
	})
}
