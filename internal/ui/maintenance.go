package ui

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/user/anyconnect-split/internal/profilesync"
)

// PreviewProfileSync returns only names selected in the local native dialog.
// The caller must revalidate the preview against its current configuration.
func PreviewProfileSync(preview profilesync.Preview) ([]string, error) {
	cmd, err := hostCommand("profile-sync", map[string]any{"preview": preview})
	if err != nil {
		return nil, err
	}
	var output bytes.Buffer
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	var result struct {
		OK    bool     `json:"ok"`
		Names []string `json:"names"`
	}
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		return nil, errors.New("节点预览窗口返回格式无效")
	}
	if !result.OK {
		return nil, nil
	}
	return result.Names, nil
}

// ShowDiagnostics receives an already redacted preview. Saving is a local,
// explicit user action inside the dialog; reports are never uploaded.
func ShowDiagnostics(text string) error {
	cmd, err := hostCommand("diagnostics", map[string]any{"report": text})
	if err != nil {
		return err
	}
	return cmd.Run()
}
