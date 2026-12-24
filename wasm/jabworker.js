// Scans camera frames with the jabstream wasm receiver off the main
// thread, the JAB Code peer of qrworker.js: symbol decoding is far
// heavier than a page can afford per camera frame.

const logging = !self.serveLoadWasm && new URLSearchParams(self.location.search).get('log') === '1';
function wlog(message) {
    if (!logging) return;
    const text = 'worker ' + String(message);
    console.debug('[serve]', text);
    try {
        fetch('/log', {
            method: 'POST',
            headers: { 'Content-Type': 'text/plain; charset=utf-8' },
            body: text,
        }).catch(() => {});
    } catch {}
}

/* uncaught worker errors otherwise reach the page as a detail-free
   'error' event; name them here where the detail still exists */
self.addEventListener('error', e => {
    wlog('uncaught ' + (e.message || 'error') + ' at ' + (e.filename || '?') + ':' + (e.lineno || 0));
});
self.addEventListener('unhandledrejection', e => {
    const reason = e.reason instanceof Error ? e.reason.name + ': ' + e.reason.message : String(e.reason);
    wlog('unhandled rejection ' + reason);
});

// An exit can occur inside the scan callback. Report it once, before
// another frame can obscure the original failure by calling a dead VM.
let stopped = false;
let stderr = '';
function fail(detail) {
    if (stopped) return;
    stopped = true;
    const message = (detail + ' ' + stderr.trim()).trim();
    wlog(message);
    postMessage({ error: 'JAB decoder stopped.', detail: message, recoverable: false });
}

const ready = (async () => {
    const started = performance.now();
    if (!self.serveLoadWasm) importScripts('/wasm_exec.js');
    // Keep only the start of Go's panic output. The page displays it
    // in developer mode and server logging still requires both opt-ins.
    if (self.fs && self.fs.writeSync) {
        const write = self.fs.writeSync.bind(self.fs);
        const decoder = new TextDecoder();
        self.fs.writeSync = (fd, bytes) => {
            if (fd === 2 && stderr.length < 1024) {
                stderr += decoder.decode(bytes.subarray(0, 1024 - stderr.length), {stream: true});
            }
            return write(fd, bytes);
        };
    }
    const go = new Go();
    /* cap the Go heap: high-resolution frames cost multi-MB
       allocations per decode, and an uncapped wasm heap only grows
       until iOS kills the worker. Near the limit the GC works
       harder instead. */
    go.env.GOMEMLIMIT = '512MiB';
    const exit = go.exit;
    go.exit = code => {
        fail('JAB runtime exited (' + code + ').');
        if (exit) exit.call(go, code);
    };
    const r = self.serveLoadWasm
        ? await self.serveLoadWasm(go.importObject)
        : await WebAssembly.instantiateStreaming(fetch('/jabstream.wasm'), go.importObject);
    go.run(r.instance).then(
        () => fail('JAB runtime ended.'),
        err => fail('JAB runtime failed: ' + String(err))
    );
    if (stopped) return;
    wlog('wasm ready ms=' + Math.round(performance.now() - started));
})().catch(err => fail('JAB decoder failed to load: ' + String(err)));

let scans = 0;
let hits = 0;
let misses = 0;
let decodeMillis = 0;
let lastReport = performance.now();
let lastMissReason = '';
let lastMissLog = 0;
function reportStats(force) {
    if (!logging) return;
    const now = performance.now();
    if (!force && now - lastReport < 5000) return;
    const average = scans ? Math.round(decodeMillis / scans) : 0;
    wlog('scans=' + scans + ' hits=' + hits + ' misses=' + misses + ' avg_ms=' + average);
    lastReport = now;
}

onmessage = async e => {
    await ready;
    if (stopped) return;
    const { width, height, buffer } = e.data;
    let result;
    const started = performance.now();
    try {
        const frame = { width, height, data: new Uint8Array(buffer) };
        result = await new Promise(resolve => jabstreamScanFrame(frame, resolve));
    } catch (err) {
        fail('JAB decode failed: ' + String(err));
        return;
    }
    if (stopped) return;
    scans++;
    const elapsed = performance.now() - started;
    decodeMillis += elapsed;
    if (result && result.miss) {
        /* diagnostic misses: the shim says why a frame was unusable.
           Log when the reason changes or every two seconds. */
        misses++;
        const now = performance.now();
        if (result.reason !== lastMissReason || now - lastMissLog > 2000) {
            wlog('miss ms=' + Math.round(elapsed) + ' ' + result.reason);
            lastMissReason = result.reason;
            lastMissLog = now;
        }
        reportStats(false);
        postMessage(null);
        return;
    }
    if (result) hits++;
    else misses++;
    reportStats(Boolean(result && result.done));
    if (!result) {
        postMessage(null);
        return;
    }
    if (result.error) {
        postMessage({ error: String(result.error), recoverable: Boolean(result.recoverable) });
        return;
    }
    if (result.sameAsLast) {
        postMessage({ sameAsLast: true });
        return;
    }
    if (result.text !== undefined) {
        postMessage({ text: result.text });
        return;
    }
    const out = {
        fileID: result.fileID, have: result.have, total: result.total, done: result.done,
    };
    if (result.done) {
        out.name = result.name;
        out.data = result.data;
    }
    postMessage(out);
};
