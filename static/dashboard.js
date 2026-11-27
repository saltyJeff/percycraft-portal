"use strict";

const consoleLines = document.getElementById("console-lines");
if (consoleLines) {
    const consoleConnection = document.getElementById("console-connection");
    const commandForm = document.getElementById("command").form;
    const commandControls = Array.from(commandForm.elements);
    const source = new EventSource("/api/console/events");
    const lines = consoleLines.textContent.split("\n").filter(Boolean);
    source.onopen = () => {
        consoleConnection.textContent = "Live console connected; lines may be missing after reconnect.";
    };
    source.onerror = () => {
        consoleConnection.textContent = "Live console disconnected; retrying…";
        commandControls.forEach(control => { control.disabled = true; });
    };
    source.onmessage = event => {
        const line = JSON.parse(event.data);
        if (typeof line !== "string") return;
        lines.push(line);
        if (lines.length > 160) lines.shift();
        consoleLines.textContent = lines.join("\n") + "\n";
    };
    source.addEventListener("runner", event => {
        const online = event.data === "true";
        consoleConnection.textContent = online ? "Runner connected; live console active." : "Runner disconnected.";
        commandControls.forEach(control => { control.disabled = !online; });
    });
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
