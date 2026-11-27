# Phase 6 SSH-only dashboard preview

Add `-f compose.dashboard.yaml` after `-f compose.external.yaml` (and any other overrides) to enable the read-only preview. The portal opens no HTTP TCP listener and publishes no dashboard port. Only the `admin` SSH role can forward to the virtual destination `localhost:8080` or `127.0.0.1:8080`.

After verifying the server's SSH host key, run `ssh -N -p <portal-port> -L 127.0.0.1:8080:localhost:8080 admin@<host>`. Open `http://127.0.0.1:8080/` in your browser. The page shows Paper availability and online/max player counts. There is no browser login, token, or cookie. Closing SSH closes the forward.

Both `http://127.0.0.1:8080/` and `http://localhost:8080/` work. The Host must be one of those two addresses, and any Origin header must match the URL in use. Anyone who can reach your local forwarding port can use it with your admin privileges, so bind it only to loopback on a trusted machine. Console, lifecycle, and authorization controls are still available in the admin SSH shell; the dashboard is currently read-only.

`go test -run TestDashboardSSHAuthorization -v` verifies forwarding-only dashboard access for admins, player denial, Host/Origin checks, and absence of a token exchange or cookie. Browser smoke testing, console streaming, and dashboard mutations are still open.
