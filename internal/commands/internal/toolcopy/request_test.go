package toolcopy

import (
	"fmt"
	"testing"
)

func TestRequestCanonicalizesVolumeReferences(t *testing.T) {
	request, err := Request(map[string]any{
		"StorageMounts": []any{
			map[string]any{
				"Name": "resolved", "MountPath": "/resolved",
				"Volume": map[string]any{"VolumeId": "vol-123", "VolumeName": "resolved-name"},
			},
			map[string]any{
				"Name": "named", "MountPath": "/named",
				"Volume": map[string]any{"VolumeName": "named-volume"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mounts, ok := request["StorageMounts"].([]map[string]any)
	if !ok || len(mounts) != 2 {
		t.Fatalf("StorageMounts = %#v", request["StorageMounts"])
	}
	resolved := mounts[0]["Volume"].(map[string]any)
	if resolved["VolumeId"] != "vol-123" {
		t.Fatalf("resolved VolumeId = %#v", resolved["VolumeId"])
	}
	if _, exists := resolved["VolumeName"]; exists {
		t.Fatalf("resolved reference retained VolumeName: %#v", resolved)
	}
	named := mounts[1]["Volume"].(map[string]any)
	if named["VolumeName"] != "named-volume" {
		t.Fatalf("named VolumeName = %#v", named["VolumeName"])
	}
	if _, exists := named["VolumeId"]; exists {
		t.Fatalf("named reference retained VolumeId: %#v", named)
	}
}

func TestRequestProjectsWAAComputerConfiguration(t *testing.T) {
	request, err := Request(map[string]any{
		"ComputerConfiguration": map[string]any{
			"WAAConfiguration": map[string]any{
				"ImageId": "img-source",
				"Resolution": map[string]any{
					"Width":  float64(1920),
					"Height": float64(1080),
				},
				"InitScript": map[string]any{
					"Type": "python", "Content": "print('ok')", "TimeoutSeconds": float64(30),
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	computer := request["ComputerConfiguration"].(map[string]any)
	waa := computer["WAAConfiguration"].(map[string]any)
	if waa["ImageId"] != "img-source" {
		t.Fatalf("ImageId = %#v", waa["ImageId"])
	}
	if fmt.Sprint(waa["Resolution"].(map[string]any)["Width"]) != "1920" {
		t.Fatalf("Resolution width = %#v", waa["Resolution"])
	}
	resolution := waa["Resolution"].(map[string]any)
	if fmt.Sprint(resolution["Height"]) != "1080" {
		t.Fatalf("Resolution height = %#v", resolution["Height"])
	}
	script := waa["InitScript"].(map[string]any)
	if script["Type"] != "python" || script["Content"] != "print('ok')" || fmt.Sprint(script["TimeoutSeconds"]) != "30" {
		t.Fatalf("InitScript = %#v", script)
	}
}

func TestRequestProjectsWAAComputerConfigurationEmptyScriptContent(t *testing.T) {
	request, err := Request(map[string]any{
		"ComputerConfiguration": map[string]any{
			"WAAConfiguration": map[string]any{
				"InitScript": map[string]any{"Content": ""},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	script := request["ComputerConfiguration"].(map[string]any)["WAAConfiguration"].(map[string]any)["InitScript"].(map[string]any)
	if script["Content"] != "" {
		t.Fatalf("Content = %#v, want empty string", script["Content"])
	}
}

func TestRequestRejectsMalformedInheritedTags(t *testing.T) {
	if _, err := Request(map[string]any{"Tags": []any{nil}}); err == nil {
		t.Fatal("malformed tags silently omitted")
	}
}

func TestRequestProjectsCustomConfigurationLivenessFields(t *testing.T) {
	request, err := Request(map[string]any{
		"CustomConfiguration": map[string]any{
			"Image": "repo/app:latest",
			"LivenessProbe": map[string]any{
				"HttpGet": map[string]any{"Path": "/health", "Port": float64(8080)},
			},
			"RestartPolicy": "Always",
			"RestartConfig": map[string]any{"MaxRestarts": float64(0)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	custom := request["CustomConfiguration"].(map[string]any)
	probe := custom["LivenessProbe"].(map[string]any)["HttpGet"].(map[string]any)
	if probe["Path"] != "/health" {
		t.Fatalf("Path = %#v", probe["Path"])
	}
	if custom["RestartPolicy"] != "Always" {
		t.Fatalf("RestartPolicy = %#v", custom["RestartPolicy"])
	}
	restart := custom["RestartConfig"].(map[string]any)
	if fmt.Sprint(restart["MaxRestarts"]) != "0" {
		t.Fatalf("MaxRestarts = %#v", restart["MaxRestarts"])
	}
}
