const developerToggle = document.querySelector('#developerMode');
let developerMode = false;
try { developerMode = localStorage.getItem('serve.developer') === '1'; } catch {}
developerToggle.checked = developerMode;
developerToggle.addEventListener('change', () => {
    developerMode = developerToggle.checked;
    try { localStorage.setItem('serve.developer', developerMode ? '1' : '0'); }
    catch { document.querySelector('#settingsStatus').textContent = 'This browser could not persist settings.'; }
});
for (const button of document.querySelectorAll('[data-open]')) {
    button.addEventListener('click', () => {
        const dialog = document.getElementById(button.dataset.open);
        const image = dialog.querySelector('img[data-src]');
        if (image && !image.hasAttribute('src')) image.src = image.dataset.src;
        dialog.showModal();
    });
}
// Another device reads the code from farther away when it fills the window.
const connectCode = document.querySelector('.connect-code');
if (connectCode) {
    connectCode.addEventListener('click', () => connectCode.classList.toggle('enlarged'));
    connectCode.closest('dialog').addEventListener('close', () => connectCode.classList.remove('enlarged'));
}
for (const button of document.querySelectorAll('[data-close]')) {
    button.addEventListener('click', () => button.closest('dialog').close());
}
// A press and a release both on the backdrop act as Escape, so the
// dialog's cancel handler can still refuse. A drag from inside, or a
// click the browser retargets to the dialog as the common ancestor of a
// press and a release on different children, is no dismissal.
function dismissOnBackdrop(dialog, allowed = () => true) {
    function onBackdrop(e) {
        if (e.target !== dialog || !allowed()) return false;
        const rect = dialog.getBoundingClientRect();
        return e.clientX < rect.left || e.clientX >= rect.right ||
            e.clientY < rect.top || e.clientY >= rect.bottom;
    }
    let pressed = false;
    dialog.addEventListener('pointerdown', e => { pressed = e.isPrimary && e.button === 0 && onBackdrop(e); });
    dialog.addEventListener('pointercancel', () => { pressed = false; });
    dialog.addEventListener('click', e => {
        const dismiss = pressed && onBackdrop(e);
        pressed = false;
        if (dismiss && dialog.dispatchEvent(new Event('cancel', { cancelable: true }))) dialog.close();
    });
}
for (const dialog of document.querySelectorAll('.utility-dialog')) dismissOnBackdrop(dialog);
