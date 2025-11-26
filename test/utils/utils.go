/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package utils

import (
	"fmt"
	"html/template"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2" // nolint:revive,staticcheck
)

const (
	defaultKindClusterName   = "workload-identity-operator-e2e"
	defaultOperatorImageName = "workload-identity-operator:e2e"
)

// Run executes the provided command within this context
func Run(cmd *exec.Cmd) (string, error) {
	dir, _ := GetProjectRoot()
	cmd.Dir = dir

	if err := os.Chdir(cmd.Dir); err != nil {
		_, _ = fmt.Fprintf(GinkgoWriter, "chdir dir: %q\n", err)
	}

	cmd.Env = append(os.Environ(), "GO111MODULE=on")
	command := strings.Join(cmd.Args, " ")
	_, _ = fmt.Fprintf(GinkgoWriter, "running: %q\n", command)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return string(output), fmt.Errorf("%q failed with error %q: %w", command, string(output), err)
	}

	return string(output), nil
}

// LoadImageToKindClusterWithName loads a local docker image to the kind cluster
func LoadImageToKindClusterWithName(name string) error {
	_, err := RunCmd("kind", "load", "docker-image", name, "--name", getKindClusterName())
	return err
}

// GetNonEmptyLines converts given command output string into individual objects
// according to line breakers, and ignores the empty elements in it.
func GetNonEmptyLines(output string) []string {
	var res []string
	elements := strings.Split(output, "\n")
	for _, element := range elements {
		if element != "" {
			res = append(res, element)
		}
	}

	return res
}

// GetProjectRoot finds the project root directory
func GetProjectRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}

	// Look for go.mod file to identify project root
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("project root not found")
		}
		dir = parent
	}
}

// getKindClusterName returns the kind cluster name from env or default
func getKindClusterName() string {
	if v, ok := os.LookupEnv("KIND_CLUSTER"); ok {
		return v
	}
	return defaultKindClusterName
}

// hasKubectlContext checks if kubectl args already contain a context flag
func hasKubectlContext(args []string) bool {
	for i, arg := range args {
		if arg == "--context" || arg == "-c" || strings.HasPrefix(arg, "--context=") {
			return true
		}
		if i > 0 && (args[i-1] == "--context" || args[i-1] == "-c") {
			return true
		}
	}
	return false
}

// RunCmd runs a command, returns combined stdout+stderr, and prints output only on error
func RunCmd(name string, args ...string) (string, error) {
	dir, _ := GetProjectRoot()

	// For kubectl commands, ensure we use the correct kind cluster context
	if name == "kubectl" && !hasKubectlContext(args) {
		context := fmt.Sprintf("kind-%s", getKindClusterName())
		args = append([]string{"--context", context}, args...)
	}

	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GO111MODULE=on")
	var outBuf, errBuf strings.Builder
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	output := outBuf.String() + errBuf.String()
	if err != nil {
		_, _ = fmt.Fprintf(os.Stdout, "%s", output)
	}
	return output, err
}

// ReadEnvFileToMap reads a .env-style file from the project root and returns a key/value map.
// Supports lines like KEY=VALUE, ignores empty lines and # comments, and strips optional quotes.
func ReadEnvFile(path string) (map[string]string, error) {
	dir, _ := GetProjectRoot()
	content, err := os.ReadFile(filepath.Join(dir, path))
	if err != nil {
		return nil, err
	}

	env := make(map[string]string)
	lines := strings.Split(string(content), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		// Strip surrounding single or double quotes
		if len(val) >= 2 {
			if (strings.HasPrefix(val, "\"") && strings.HasSuffix(val, "\"")) ||
				(strings.HasPrefix(val, "'") && strings.HasSuffix(val, "'")) {
				val = val[1 : len(val)-1]
			}
		}
		env[key] = val
	}
	return env, nil
}

func DeployTemplateFile(path string, data map[string]string) (string, error) {
	dir, _ := GetProjectRoot()
	content, err := os.ReadFile(filepath.Join(dir, path))
	if err != nil {
		return "", err
	}

	tmpl, err := template.New("template").Parse(string(content))
	if err != nil {
		return "", err
	}
	var result strings.Builder
	if err := tmpl.Execute(&result, data); err != nil {
		return "", err
	}
	// Apply rendered manifest directly via stdin with correct kind cluster context
	context := fmt.Sprintf("kind-%s", getKindClusterName())
	cmd := exec.Command("kubectl", "--context", context, "apply", "-f", "-")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GO111MODULE=on")
	cmd.Stdin = strings.NewReader(result.String())
	var outBuf, errBuf strings.Builder
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		output := outBuf.String() + errBuf.String()
		// Print output for debugging and return error with context
		_, _ = fmt.Fprintf(os.Stdout, "%s", output)
		return output, err
	}
	return outBuf.String(), nil
}

// InstallOperator installs the operator on the kind cluster
// It builds the operator image, loads it into kind, installs CRDs, and deploys the operator
// If image is provided, it will be used; otherwise builds a default image
func InstallOperator() error {
	// Build the operator image
	if _, err := RunCmd("make", "docker-build", fmt.Sprintf("IMG=%s", defaultOperatorImageName)); err != nil {
		return fmt.Errorf("failed to build operator image: %w", err)
	}

	// Load image into kind cluster
	if err := LoadImageToKindClusterWithName(defaultOperatorImageName); err != nil {
		return fmt.Errorf("failed to load operator image into kind: %w", err)
	}

	// Ensure kubectl context is set for make commands
	context := fmt.Sprintf("kind-%s", getKindClusterName())
	if _, err := RunCmd("kubectl", "config", "use-context", context); err != nil {
		return fmt.Errorf("failed to set kubectl context: %w", err)
	}

	// Install CRDs
	if _, err := RunCmd("make", "install"); err != nil {
		return fmt.Errorf("failed to install CRDs: %w", err)
	}

	// Deploy operator with the built image
	// The namespace (workload-identity-operator-system) is set in config/default/kustomization.yaml
	if _, err := RunCmd("make", "deploy", fmt.Sprintf("IMG=%s", defaultOperatorImageName)); err != nil {
		return fmt.Errorf("failed to deploy operator: %w", err)
	}

	return nil
}
