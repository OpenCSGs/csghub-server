package common

import (
	"fmt"
	"strconv"
	"strings"

	"opencsg.com/csghub-server/common/types"
)

func GetNamespaceAndNameFromGitPath(gitpath string) (string, string, error) {
	if gitpath == "" {
		return "", "", fmt.Errorf("empty git path %s", gitpath)
	}
	var fields []string
	idx := strings.Index(gitpath, "_")
	if idx > -1 && idx+1 < len(gitpath) {
		fields = strings.Split(gitpath[idx+1:], "/")
	} else {
		fields = strings.Split(gitpath, "/")
	}
	if len(fields) != 2 {
		return "", "", fmt.Errorf("empty git path %s", gitpath)
	}
	return fields[0], fields[1], nil
}

func GetValidSceneType(deployType int) types.SceneType {
	switch deployType {
	case types.SpaceType:
		return types.SceneSpace
	case types.InferenceType:
		return types.SceneModelInference
	case types.FinetuneType:
		return types.SceneModelFinetune
	case types.ServerlessType:
		return types.SceneModelServerless
	case types.NotebookType:
		return types.SceneModelInference
	case types.SandboxType:
		return types.SceneSpace
	default:
		return types.SceneUnknow
	}
}

func UpdateEvaluationEnvHardware(env map[string]string, hardware types.HardWare) {
	xpuNum := "0"
	if hardware.Gpu.Num != "" {
		env["GPU_NUM"] = hardware.Gpu.Num
		xpuNum = hardware.Gpu.Num
	} else if hardware.Npu.Num != "" {
		env["NPU_NUM"] = hardware.Npu.Num
		xpuNum = hardware.Npu.Num
	} else if hardware.Gcu.Num != "" {
		env["GCU_NUM"] = hardware.Gcu.Num
		xpuNum = hardware.Gcu.Num
	} else if hardware.Mlu.Num != "" {
		env["MLU_NUM"] = hardware.Mlu.Num
		xpuNum = hardware.Mlu.Num
	} else if hardware.Dcu.Num != "" {
		env["DCU_NUM"] = hardware.Dcu.Num
		xpuNum = hardware.Dcu.Num
	} else if hardware.GPGpu.Num != "" {
		env["GPGPU_NUM"] = hardware.GPGpu.Num
		xpuNum = hardware.GPGpu.Num
	} else if hardware.Tpu.Num != "" {
		env["TPU_NUM"] = hardware.Tpu.Num
		xpuNum = hardware.Tpu.Num
	}
	if xpuNum != "0" {
		env["GPU_NUM"] = xpuNum
	}
}

func ResourceType(hardware types.HardWare) types.ResourceType {
	resourceType := types.ResourceTypeCPU
	if hardware.Gpu.Num != "" {
		resourceType = types.ResourceTypeGPU
	} else if hardware.Npu.Num != "" {
		resourceType = types.ResourceTypeNPU
	} else if hardware.Mlu.Num != "" {
		resourceType = types.ResourceTypeMLU
	} else if hardware.Gcu.Num != "" {
		resourceType = types.ResourceTypeGCU
	} else if hardware.Dcu.Num != "" {
		resourceType = types.ResourceTypeDCU
	} else if hardware.GPGpu.Num != "" {
		resourceType = types.ResourceTypeGPGPU
	} else if hardware.Tpu.Num != "" {
		resourceType = types.ResourceTypeTPU
	}
	return resourceType
}

func GetResourceAndType(hardware types.HardWare) (string, string) {
	resource := hardware.Cpu.Num + "vCPU·" + hardware.Memory
	resourceType := ""
	if hardware.Gpu.Num != "" {
		resourceType = hardware.Gpu.Type
		resource += "·" + hardware.Gpu.Num + "GPU"
	} else if hardware.Npu.Num != "" {
		resourceType = hardware.Npu.Type
		resource += "·" + hardware.Npu.Num + "NPU"
	} else if hardware.Mlu.Num != "" {
		resourceType = hardware.Mlu.Type
		resource += "·" + hardware.Mlu.Num + "Mlu"
	} else if hardware.Gcu.Num != "" {
		resourceType = hardware.Gcu.Type
		resource += "·" + hardware.Gcu.Num + "GCU"
	} else if hardware.Dcu.Num != "" {
		resourceType = hardware.Dcu.Type
		resource += "·" + hardware.Dcu.Num + "Dcu"
	} else if hardware.Tpu.Num != "" {
		resourceType = hardware.Tpu.Type
		resource += "·" + hardware.Tpu.Num + "Tpu"
	} else {
		resourceType = hardware.Cpu.Type
	}
	return resource, resourceType
}

func ContainsGraphicResource(hardware types.HardWare) bool {
	if hardware.Gpu.Num != "" || hardware.Npu.Num != "" ||
		hardware.Gcu.Num != "" || hardware.Mlu.Num != "" ||
		hardware.Dcu.Num != "" || hardware.GPGpu.Num != "" ||
		hardware.Tpu.Num != "" {
		return true
	}
	return false
}

func GetXPUNumber(hardware types.HardWare) (int, error) {
	var xpuNumStr = "0"
	if hardware.Gpu.Num != "" {
		xpuNumStr = hardware.Gpu.Num
	} else if hardware.Npu.Num != "" {
		xpuNumStr = hardware.Npu.Num
	} else if hardware.Gcu.Num != "" {
		xpuNumStr = hardware.Gcu.Num
	} else if hardware.Mlu.Num != "" {
		xpuNumStr = hardware.Mlu.Num
	} else if hardware.Dcu.Num != "" {
		xpuNumStr = hardware.Dcu.Num
	} else if hardware.GPGpu.Num != "" {
		xpuNumStr = hardware.GPGpu.Num
	} else if hardware.Tpu.Num != "" {
		xpuNumStr = hardware.Tpu.Num
	}
	xpuNum, err := strconv.Atoi(xpuNumStr)
	return xpuNum, err
}

// DeploymentWorkflowID returns the stable Temporal identifier for a deployment lifecycle.
func DeploymentWorkflowID(deployType int, gitPath string, id int64) string {
	names := map[int]string{0: "space", 1: "model", 2: "finetune", 3: "serverless", 4: "evaluation", 5: "notebook", 7: "sandbox", 8: "sandbox-ephemeral"}
	name, ok := names[deployType]
	if !ok {
		name = "unknown"
	}
	path := strings.ReplaceAll(gitPath, "/", "-")
	if len(path) > 20 {
		path = path[:20]
	}
	if path == "" {
		return fmt.Sprintf("deploy-%s-%d", name, id)
	}
	return fmt.Sprintf("deploy-%s-%s-%d", name, path, id)
}
