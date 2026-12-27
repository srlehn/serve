// For the standalone page, whose packer embeds the loader, and for a page of
// test runs that makes its codes itself.
const ready = (async () => {
    const go = new Go();
    const r = await self.serveLoadWasm(go.importObject);
    go.run(r.instance).catch(err => postMessage({error: String(err)}));
})();
onmessage = async e => {
    try {
        await ready;
        if (e.data.type === 'warm') {
            serveWarm();
        } else if (e.data.type === 'prepare') {
            const err = servePrepare(e.data);
            if (err) throw new Error(err);
            postMessage({ready: true});
        } else if (e.data.type === 'change') {
            const err = serveChange(e.data);
            if (err) throw new Error(err);
        } else {
            const frame = await serveFrame();
            // null while the still code drawn last stays
            if (frame !== undefined) postMessage({frame}, frame ? [frame.image] : []);
        }
    } catch (err) {
        postMessage({error: err.message || String(err)});
    }
};
