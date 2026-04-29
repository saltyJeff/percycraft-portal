package main

import (
    "fmt"
    "strings"
    "time"
    "golang.org/x/term"
)

// printUserStats displays active user connections in a formatted table.
func printUserStats(t *term.Terminal) {
    stats := tracker.GetUserStats()
    if len(stats) == 0 {
        t.Write([]byte("No active user connections.\r\n"))
        return
    }
    t.Write([]byte(fmt.Sprintf("%-20s %-20s %-10s\r\n", "Username", "Ports", "Connected")))
    t.Write([]byte(strings.Repeat("-", 55) + "\r\n"))
    for _, stat := range stats {
        portsStr := strings.Trim(strings.Join(strings.Fields(fmt.Sprint(stat.Ports)), ", "), "[]")
        if portsStr == "" {
            portsStr = "none"
        }
        t.Write([]byte(fmt.Sprintf("%-20s %-20s %-10s\r\n", stat.Username, portsStr, stat.Duration.Round(time.Second))))
    }
}
