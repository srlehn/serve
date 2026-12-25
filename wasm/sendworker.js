// For the standalone page, whose packer embeds the loader, and for a page of
// hands-free runs that makes its codes itself.
const ready = (async () => {
    const go = new Go();
    const r = await self.serveLoadWasm(go.importObject);
    go.run(r.instance).catch(err => postMessage({error: String(err)}));
})();
onmessage = async e => {
    try {
        await ready;
        if (e.data.type === 'prepare') {
            const err = servePrepare(e.data);
            if (err) throw new Error(err);
            postMessage({ready: true});
        } else if (e.data.type === 'change') {
            const err = serveChange(e.data);
            if (err) throw new Error(err);
        } else {
            const from = performance.now();
            const frame = serveFrame();
            const ms = performance.now() - from; // for the test runs
            if (typeof frame === 'string') throw new Error(frame);
            // null while the still code drawn last stays
            postMessage({frame, ms}, frame ? [frame.code.buffer] : []);
        }
    } catch (err) {
        postMessage({error: err.message || String(err)});
    }
};
