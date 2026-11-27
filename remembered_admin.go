package main

import (
	"fmt"
	"io"
	"time"
)

func runRememberedCommand(out io.Writer, a *rememberedAuth, verb, arg string) {
	switch verb {
	case "auth-list":
		if arg != "" {
			fmt.Fprintln(out, "Usage: auth-list")
			return
		}
		entries, err := a.list()
		if err != nil {
			fmt.Fprintln(out, "Could not list accounts:", err)
			return
		}
		if len(entries) == 0 {
			fmt.Fprintln(out, "No remembered accounts.")
			return
		}
		fmt.Fprintf(out, "%20s  %-16s  %-32s  %s\n", "ID", "Username", "UUID", "Last password login (UTC)")
		for _, entry := range entries {
			name := entry.Username
			if name == "" {
				name = "(unknown)"
			}
			if _, err := fmt.Fprintf(out, "%20d  %-16s  %-32s  %s\n", entry.ID, name, entry.UUID, entry.At.Format(time.RFC3339)); err != nil {
				return
			}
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
