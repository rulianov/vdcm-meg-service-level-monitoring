// Command metric-inventory regenerates internal/metrics/families.yaml from the Grafana dashboards and the two captures
// under reference/ (it only reads them). Run it from anywhere inside the project: go run ./tools/metric-inventory, or
// go generate ./internal/metrics.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"vdcm-monitor/internal/metrics/familygen"
	"vdcm-monitor/internal/scrape"
)

func main() {
	root, err := projectRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "metric-inventory:", err)
		os.Exit(1)
	}
	b, err := familygen.Generate(familygen.Options{Root: root, DropRule: scrape.DropRule})
	if err != nil {
		fmt.Fprintln(os.Stderr, "metric-inventory:", err)
		os.Exit(1)
	}
	out := filepath.Join(root, "internal", "metrics", "families.yaml")
	if err := os.WriteFile(out, b, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "metric-inventory:", err)
		os.Exit(1)
	}
	fmt.Println("wrote", out)
}

// projectRoot walks up from the working directory to the folder that holds go.mod.
func projectRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod above the working directory")
		}
		dir = parent
	}
}
