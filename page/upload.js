const uploadForm = document.querySelector('#uploadForm');
const uploadInput = uploadForm.querySelector('input[type="file"]');
const uploadButton = uploadForm.querySelector('button[type="submit"]');
const uploadStatus = uploadForm.querySelector('#uploadStatus');
const uploadDialog = document.querySelector('#uploadDialog');
const cancelUpload = document.querySelector('#cancelUpload');
const refreshListing = document.querySelector('#refreshListing');
const uploadConfirm = document.querySelector('#uploadConfirm');
let uploadRequest = null, listingDirty = false;
cancelUpload.addEventListener('click', () => { if (uploadRequest) uploadRequest.abort(); });
refreshListing.addEventListener('click', () => location.reload());
uploadDialog.addEventListener('cancel', e => { if (uploadRequest) e.preventDefault(); });
uploadDialog.addEventListener('close', () => { if (listingDirty) location.reload(); });
function finishUpload(request) {
    if (uploadRequest !== request) return;
    uploadRequest = null;
    uploadInput.disabled = false;
    uploadButton.disabled = false;
    uploadForm.removeAttribute('aria-busy');
    uploadConfirm.disabled = false;
    cancelUpload.disabled = true;
    uploadDialog.querySelector('[data-close]').disabled = false;
    refreshListing.hidden = false;
    listingDirty = true;
}
uploadForm.addEventListener('submit', e => {
    e.preventDefault();
    startUpload(true);
});
// Only the form's confirmation lets an upload replace files; the
// listing can be older than what is on the server by now.
function startUpload(replace) {
    if (uploadRequest) return;
    const fileCount = uploadInput.files.length;
    if (!fileCount) {
        uploadStatus.textContent = 'choose at least one file';
        return;
    }

    const request = new XMLHttpRequest();
    const data = new FormData(uploadForm);
    uploadRequest = request;
    uploadConfirm.disabled = true;
    cancelUpload.disabled = false;
    refreshListing.hidden = true;
    uploadDialog.querySelector('[data-close]').disabled = true;
    uploadInput.disabled = true;
    uploadButton.disabled = true;
    uploadForm.setAttribute('aria-busy', 'true');
    uploadStatus.textContent = 'uploading';
    request.upload.addEventListener('progress', event => {
        if (!event.lengthComputable) return;
        const percent = Math.min(100, Math.round(event.loaded * 100 / event.total));
        uploadStatus.textContent = 'uploading ' + percent + '%';
    });
    request.addEventListener('load', () => {
        if (request.status >= 200 && request.status < 300) {
            uploadStatus.textContent = fileCount === 1
                ? 'upload complete'
                : fileCount + ' uploads complete';
            uploadInput.value = '';
        } else {
            const detail = request.responseText.trim();
            uploadStatus.textContent = detail || 'upload failed (' + request.status + ')';
            if (request.status === 409) uploadStatus.textContent += '. ' + confirmReplace;
        }
        finishUpload(request);
    });
    request.addEventListener('error', () => {
        uploadStatus.textContent = 'upload failed: network error';
        finishUpload(request);
    });
    request.addEventListener('abort', () => {
        uploadStatus.textContent = 'upload cancelled';
        finishUpload(request);
    });
    const target = new URL(uploadForm.action);
    target.searchParams.set('replace', String(replace));
    request.open('POST', target);
    request.send(data);
}
const confirmReplace = 'Confirm to replace, then upload.';
// Files dropped on the listing go through the upload dialog. A drop
// that would replace a listed name, or holds a name twice, waits
// there for the confirmation; any other starts at once and replaces
// nothing.
const isFileDrag = e => e.dataTransfer && e.dataTransfer.types.includes('Files');
let dragDepth = 0;
listing.addEventListener('dragenter', e => {
    if (!isFileDrag(e)) return;
    dragDepth++;
    listing.classList.add('drop-target');
});
listing.addEventListener('dragleave', e => {
    if (isFileDrag(e) && --dragDepth <= 0) {
        dragDepth = 0;
        listing.classList.remove('drop-target');
    }
});
listing.addEventListener('dragover', e => {
    if (!isFileDrag(e)) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = uploadRequest ? 'none' : 'copy';
});
listing.addEventListener('drop', e => {
    if (!isFileDrag(e)) return;
    e.preventDefault();
    dragDepth = 0;
    listing.classList.remove('drop-target');
    if (uploadRequest || !e.dataTransfer.files.length) return;
    uploadInput.files = e.dataTransfer.files;
    if (!uploadDialog.open) uploadDialog.showModal();
    const listed = new Set('apart' in uploadForm.dataset ? [] : [...listing.querySelectorAll('.file-entry[data-name]')].map(row => row.dataset.name));
    const names = [...uploadInput.files].map(file => file.name);
    const replaced = names.filter((name, i) => listed.has(name) || names.indexOf(name) !== i);
    uploadConfirm.checked = false;
    if (!replaced.length) startUpload(false);
    else uploadStatus.textContent = 'Already listed, or dropped twice: ' + replaced.join(', ') + '. ' + confirmReplace;
});
