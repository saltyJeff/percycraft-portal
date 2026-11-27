package main

import (
	"fmt"
	"io"
	"time"
)

func runRememberedCommand(out io.Writer, a *rememberedAuth, verb, arg string) {
	switch verb {
	case "auth-list":
		entries, more, err := a.list(arg)
		if err != nil {
			fmt.Fprintln(out, "Could not list accounts:", err)
			return
		}
		if len(entries) == 0 {
			fmt.Fprintln(out, "No further remembered accounts.")
			return
		}
		for _, entry := range entries {
			fmt.Fprintf(out, "%s  %s\n", entry.ID, entry.At.Format(time.RFC3339Nano))
		}
		if more {
			fmt.Fprintf(out, "Next page: auth-list %s\n", entries[len(entries)-1].ID)
		}
	case "auth-revoke":
		if arg == "" {
			fmt.Fprintln(out, "Usage: auth-revoke <id>")
			return
		}
		if err := a.revoke(arg); err != nil {
			fmt.Fprintln(out, "Could not revoke account:", err)
			return
		}
		fmt.Fprintln(out, "Account authorization removed if present.")
	case "auth-revoke-all":
		if arg != "confirm" {
			fmt.Fprintln(out, "Usage: auth-revoke-all confirm")
			return
		}
		if err := a.revoke(""); err != nil {
			fmt.Fprintln(out, "Could not revoke accounts:", err)
			return
		}
		fmt.Fprintln(out, "All remembered authorizations removed.")
	}
}
