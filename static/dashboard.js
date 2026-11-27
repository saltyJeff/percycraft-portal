"use strict";

const consoleLines = document.getElementById("console-lines");
if (consoleLines) {
    const consoleConnection = document.getElementById("console-connection");
    const commandForm = document.getElementById("command").form;
    const commandControls = Array.from(commandForm.elements);
    const commandInput = document.getElementById("command");
    const commandResult = document.getElementById("command-result");
    let online = !commandInput.disabled;
    let sending = false;
    const updateControls = () => commandControls.forEach(control => { control.disabled = !online || sending; });
    commandForm.addEventListener("submit", async event => {
        event.preventDefault();
        if (!online || sending) return;
        sending = true;
        updateControls();
        try {
            const response = await fetch(commandForm.action, {
                method: "POST", mode: "same-origin", referrerPolicy: "same-origin",
                headers: {Accept: "application/json"},
                body: new URLSearchParams({command: commandInput.value}),
                signal: AbortSignal.timeout(6000),
            });
            if (!response.ok) {
                commandResult.textContent = (await response.text()).trim() || `HTTP ${response.status}`;
                return;
            }
            commandInput.value = "";
            commandResult.textContent = "Sent to the runner. Check the output for the result.";
        } catch {
            commandResult.textContent = "Delivery uncertain. Check the output before retrying.";
        } finally {
            sending = false;
            updateControls();
        }
    });
    const source = new EventSource("/api/console/events");
    const lines = consoleLines.textContent.split("\n").filter(Boolean);
    source.onopen = () => {
        consoleConnection.textContent = "Live console connected; lines may be missing after reconnect.";
    };
    source.onerror = () => {
        consoleConnection.textContent = "Live console disconnected; retrying…";
        online = false;
        updateControls();
    };
    source.onmessage = event => {
        const line = JSON.parse(event.data);
        if (typeof line !== "string") return;
        lines.push(line);
        if (lines.length > 160) lines.shift();
        const atBottom = consoleLines.scrollHeight - consoleLines.scrollTop - consoleLines.clientHeight < 8;
        consoleLines.textContent = lines.join("\n") + "\n";
        if (atBottom) consoleLines.scrollTop = consoleLines.scrollHeight;
    };
    source.addEventListener("runner", event => {
        online = event.data === "true";
        consoleConnection.textContent = online ? "Runner connected; live console active." : "Runner disconnected.";
        updateControls();
    });
}

function durationLabel(seconds) {
    if (!Number.isFinite(seconds) || seconds < 0) return "Unknown";
    const days = Math.floor(seconds / 86400);
    const hours = Math.floor(seconds / 3600) % 24;
    const minutes = Math.floor(seconds / 60) % 60;
    const remainder = Math.floor(seconds) % 60;
    return `${days ? `${days}d ` : ""}${days || hours ? `${hours}h ` : ""}${days || hours || minutes ? `${minutes}m ` : ""}${remainder}s`;
}

if (document.getElementById("paper-status")) {
    const formatMiB = bytes => `${(bytes / (1024 * 1024)).toFixed(1)} MiB`;
    const pollPaper = async () => {
        try {
            const response = await fetch("/api/status", {signal: AbortSignal.timeout(5000)});
            if (!response.ok) throw new Error("Status unavailable");
            const data = await response.json();
            document.getElementById("paper-reachable").textContent = data.reachable ? "Reachable" : "Unavailable";
            document.getElementById("paper-players").textContent = `${data.online} / ${data.max}`;
            document.getElementById("paper-uptime").textContent = data.reachable ? durationLabel(data.observed_uptime_seconds) : "Unavailable";
        } catch {
            document.getElementById("paper-reachable").textContent = "Status unavailable";
            document.getElementById("paper-players").textContent = "Unknown";
            document.getElementById("paper-uptime").textContent = "Unknown";
        }
        try {
            const response = await fetch("/api/diagnostics", {signal: AbortSignal.timeout(5000)});
            if (!response.ok) throw new Error("Diagnostics unavailable");
            const diag = await response.json();
            document.getElementById("diag-uptime").textContent = durationLabel(diag.uptime_seconds);
            document.getElementById("diag-ssh").textContent = String(diag.active_ssh_connections);
            document.getElementById("diag-gameplay").textContent = String(diag.active_gameplay_connections);
            document.getElementById("diag-pending").textContent = `${diag.pending_detections} / ${diag.pending_authentications}`;
            document.getElementById("diag-rejected").textContent = `${diag.rejected_connections} / ${diag.rejected_authentications}`;
            document.getElementById("diag-runner").textContent = !diag.runner_configured ? "Not configured" :
                diag.runner_connected ? "Connected" : "Disconnected";
            document.getElementById("diag-memory").textContent = `${formatMiB(diag.memory_alloc_bytes)} / ${formatMiB(diag.memory_sys_bytes)}`;
            document.getElementById("diag-goroutines").textContent = String(diag.goroutines);
        } catch {
            document.getElementById("diag-uptime").textContent = "Unavailable";
        }
        window.setTimeout(pollPaper, 5000);
    };
    window.setTimeout(pollPaper, 5000);
}

const lifecycleForm = document.getElementById("lifecycle-form");
if (lifecycleForm) {
    const status = document.getElementById("lifecycle-status");
    const buttons = Array.from(lifecycleForm.querySelectorAll("button"));
    const disable = value => buttons.forEach(button => { button.disabled = value; });
    let submitting = false;
    const refresh = async () => {
        if (submitting) return;
        try {
            const response = await fetch("/api/lifecycle/status", {signal: AbortSignal.timeout(6000)});
            if (!response.ok) throw new Error("Status unavailable");
            const data = await response.json();
            if (submitting) return;
            status.textContent = data.pending ? `Operation pending — ${data.state}` :
                `${data.state}${data.result ? ` — ${data.result}` : ""}`;
            document.getElementById("container-uptime").textContent = data.running && data.started_at ?
                durationLabel((Date.now() - Date.parse(data.started_at)) / 1000) : "Unknown";
            disable(data.pending || data.state === "UNREACHABLE");
        } catch {
            if (!submitting) {
                status.textContent = "Lifecycle status unavailable.";
                disable(true);
            }
        }
    };
    lifecycleForm.addEventListener("submit", async event => {
        event.preventDefault();
        if (submitting || !event.submitter || event.submitter.disabled) return;
        const action = event.submitter.textContent.trim().toLowerCase();
        if (action !== "start" && !window.confirm(`${event.submitter.textContent.trim()} Paper?`)) return;
        submitting = true;
        disable(true);
        try {
            const response = await fetch(event.submitter.formAction, {
                method: "POST",
                body: action === "start" ? undefined : new URLSearchParams({confirm: "yes"}),
                signal: AbortSignal.timeout(6000),
            });
            status.textContent = response.status === 202 ? "Operation accepted; waiting for observed state…" :
                `Operation not accepted (HTTP ${response.status}).`;
        } catch {
            status.textContent = "Delivery uncertain; check status before retrying.";
        } finally {
            submitting = false;
        }
    });
    const poll = async () => {
        await refresh();
        window.setTimeout(poll, 2000);
    };
    poll();
}
