// Command isp-credentials imports an ISP credential from standard input into
// Windows Credential Manager. It never accepts or prints secrets as arguments.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/user/anyconnect-split/internal/config"
	"github.com/user/anyconnect-split/internal/credential"
)

func main() {
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	decoder := json.NewDecoder(io.LimitReader(os.Stdin, 16*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || strings.TrimSpace(input.Username) == "" || input.Password == "" {
		fmt.Fprintln(os.Stderr, "Invalid ISP credential input")
		os.Exit(1)
	}
	if err := credential.Write(config.DefaultISPCredentialTarget, input.Username, input.Password); err != nil {
		fmt.Fprintln(os.Stderr, "Unable to save ISP credentials to Windows Credential Manager")
		os.Exit(1)
	}
	fmt.Println("ISP credentials saved to Windows Credential Manager")
}
