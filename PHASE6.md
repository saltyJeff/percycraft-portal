# Phase 6 SSH-only dashboard preview

Add `-f compose.dashboard.yaml` after `-f compose.external.yaml` (and any other overrides) to enable the read-only preview. The portal opens no HTTP TCP listener and publishes no dashboard port. Only the `admin` SSH role can forward to the virtual destination `localhost:8080` or `127.0.0.1:8080`.

1. After verifying the server's SSH host key, connect with `ssh -p <portal-port> -L 127.0.0.1:8080:localhost:8080 admin@<host>`. Keep that SSH connection open and bind the forward only to loopback.
2. Type `dashboard` in that SSH shell. Open `http://127.0.0.1:8080/` and paste the one-time token into the form. Do not put the token in a URL.
3. The status page shows Paper availability and online/max player counts. Refresh it to update the values. The browser session lasts up to one hour and is valid only over the SSH connection that issued it. Use the exact `127.0.0.1` URL; the browser Host and POST Origin are checked.

The cookie is HttpOnly and SameSite=Strict. It is not marked Secure because the browser uses local HTTP carried inside SSH. Don't share the loopback forward or browse it from another machine. Console, lifecycle, and authorization controls remain in the SSH shell, not this dashboard.

`go test -run TestDashboardSSHAuthorization -v` exercises the SSH tunnel, player denial, bootstrap body limits, Host/Origin checks, token replay, status, cross-connection cookie denial, and reconnection. Real browser smoke testing, console streaming, and administrative mutations are still open.
