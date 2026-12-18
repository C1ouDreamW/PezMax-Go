package kadmin

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type assistantDeployment struct {
	NodePath   string
	CLIPath    string
	BundleDir  string
	StorageDir string
	CatalogURL string
}

func assistantEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("KADMIN_ASSISTANT_ENABLED")), "true")
}

func loadAssistantDeployment() (assistantDeployment, error) {
	node := strings.TrimSpace(os.Getenv("KADMIN_DSH_NODE"))
	if node == "" {
		resolved, err := exec.LookPath("node")
		if err != nil {
			return assistantDeployment{}, fmt.Errorf("DSH Node executable is required")
		}
		node = resolved
	}
	workingDirectory, err := os.Getwd()
	if err != nil {
		return assistantDeployment{}, err
	}
	catalog := strings.TrimSpace(os.Getenv("KADMIN_DATUM_BASE_URL"))
	if catalog == "" {
		catalog = "http://127.0.0.1:9033"
	}
	result := assistantDeployment{NodePath: node, CLIPath: strings.TrimSpace(os.Getenv("KADMIN_DSH_CLI")), BundleDir: strings.TrimSpace(os.Getenv("KADMIN_ASSISTANT_BUNDLE_DIR")), CatalogURL: catalog,
		StorageDir: strings.TrimSpace(os.Getenv("KADMIN_ASSISTANT_STORAGE"))}
	if result.BundleDir == "" {
		result.BundleDir = filepath.Join(workingDirectory, "..", "PezMax-Agent", "dsh")
	}
	if result.StorageDir == "" {
		result.StorageDir = filepath.Join(workingDirectory, "data", "assistant")
	}
	result.StorageDir, err = filepath.Abs(result.StorageDir)
	if err != nil {
		return assistantDeployment{}, err
	}
	result.BundleDir, err = filepath.Abs(result.BundleDir)
	if err != nil {
		return assistantDeployment{}, err
	}
	for label, value := range map[string]string{"node": result.NodePath, "cli": result.CLIPath, "bundle": result.BundleDir, "storage": result.StorageDir} {
		if value == "" || !filepath.IsAbs(value) {
			return assistantDeployment{}, fmt.Errorf("assistant %s path is not configured", label)
		}
	}
	return result, nil
}

func ownerHash(ownerID int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d", ownerID)))
	return hex.EncodeToString(sum[:16])
}

func nestedMap(root map[string]any, key string) map[string]any {
	if value, ok := root[key].(map[string]any); ok {
		return value
	}
	value := make(map[string]any)
	root[key] = value
	return value
}
