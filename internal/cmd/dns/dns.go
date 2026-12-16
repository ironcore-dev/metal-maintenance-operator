// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package dns

import (
	"fmt"
	"os"
)

// LoadTemplate loads the DNS record template from a file on disk.
func LoadTemplate(templatePath string) (string, error) {
	templateText, err := os.ReadFile(templatePath) // #nosec G304 -- Administrator selects this configuration file explicitly.
	if err != nil {
		return "", fmt.Errorf("failed to read DNS record template file: %w", err)
	}
	if len(templateText) == 0 {
		return "", fmt.Errorf("DNS record template file is empty: %s", templatePath)
	}
	return string(templateText), nil
}
