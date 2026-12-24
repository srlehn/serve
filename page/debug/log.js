function qlog(message) {
    if (!developerMode) return;
    const text = String(message);
    console.debug('[serve]', text);
    try {
        fetch('/log', {
            method: 'POST',
            headers: { 'Content-Type': 'text/plain; charset=utf-8' },
            body: text,
            keepalive: true,
        }).catch(() => {});
    } catch {}
}
window.addEventListener('error', e => {
    qlog('window error ' + e.message + ' at ' + (e.filename || '?') + ':' + (e.lineno || 0));
});
window.addEventListener('unhandledrejection', e => {
    const reason = e.reason instanceof Error
        ? e.reason.name + ': ' + e.reason.message
        : String(e.reason);
    qlog('unhandled rejection ' + reason);
});
qlog('page ready secure=' + window.isSecureContext + ' scheme=' + location.protocol.slice(0, -1));
// workerScript lets a scanner's worker log too.
function workerScript(url) {
    if (developerMode) url.searchParams.set('log', '1');
    return url;
}
