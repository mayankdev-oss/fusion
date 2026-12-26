//go:build !portable

package providers

import (
	"errors"
	"os/exec"
)

func googlePython() (string, error) {
	for _, name := range []string{"python", "python3"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", errors.New("Python not found on PATH. Use the portable Windows build or install Python and google-ai-mode-py")
}

const googleHelperName = "Python package"

const googleImportError = "use the portable Windows build or install google-ai-mode-py in the active Python environment"
