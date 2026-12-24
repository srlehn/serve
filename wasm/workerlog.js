// Goes before the code of a scanner's worker in a debug build of serve,
// when the page asks for a worker that logs.
self.serveWorkerLog = message => {
    const text = 'worker ' + String(message);
    console.debug('[serve]', text);
    try {
        fetch('/log', {
            method: 'POST',
            headers: { 'Content-Type': 'text/plain; charset=utf-8' },
            body: text,
        }).catch(() => {});
    } catch {}
};
