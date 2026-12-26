const sortName = document.querySelector('#sortName');
const listing = document.querySelector('.file-list');
const sortSize = document.querySelector('#sortSize');
let ascending = true, sortKey = 'name';
function sortRows(key) {
    ascending = key === sortKey ? !ascending : key === 'name';
    sortKey = key;
    const rows = [...listing.querySelectorAll('.file-entry:not(.current-directory)')];
    rows.sort((a, b) => {
        const directoryOrder = Number(b.dataset.directory) - Number(a.dataset.directory);
        if (directoryOrder) return directoryOrder;
        const nameOrder = a.dataset.name < b.dataset.name ? -1 : a.dataset.name > b.dataset.name ? 1 : 0;
        if (sortKey === 'size') {
            const x = BigInt(a.dataset.size), y = BigInt(b.dataset.size);
            if (x < 0n || y < 0n) return Number(x < 0n) - Number(y < 0n) || nameOrder;
            if (x !== y) return (x < y ? -1 : 1) * (ascending ? 1 : -1);
            return nameOrder;
        }
        return nameOrder * (ascending ? 1 : -1);
    });
    listing.append(...rows);
    for (const [column, button] of [['name', sortName], ['size', sortSize]]) {
        const active = sortKey === column;
        button.querySelector('span').textContent = active ? (ascending ? '↑' : '↓') : '';
        button.setAttribute('aria-label', 'Sort by ' + column + ', ' +
            ((active ? ascending : column === 'size') ? 'descending' : 'ascending'));
    }
}
sortName.addEventListener('click', () => sortRows('name'));
sortSize.addEventListener('click', () => sortRows('size'));

// What is selected goes by the actions of the folder's own row, as one archive.
const selectAll = document.querySelector('#selectAll');
const clearSelection = document.querySelector('#clearSelection');
const folderRow = listing.querySelector('.current-directory');
const folderName = folderRow.querySelector('.file-name > span');
const folderText = [folderName.textContent, folderName.title];
const folderActions = [...folderRow.querySelectorAll('a')].map(link => ({link, href: link.href, name: link.dataset.name, title: link.title, label: link.getAttribute('aria-label')}));
function showSelection() {
    const boxes = [...listing.querySelectorAll('.select')];
    const names = boxes.filter(box => box.checked).map(box => box.closest('.file-entry').dataset.name);
    const count = names.length;
    selectAll.disabled = !boxes.length;
    selectAll.checked = count > 0 && count === boxes.length;
    selectAll.indeterminate = count > 0 && count < boxes.length;
    folderRow.classList.toggle('selection', count > 0);
    clearSelection.hidden = !count;
    [folderName.textContent, folderName.title] = count ? [count + ' selected', 'The buttons of this row send what is selected'] : folderText;
    const what = count === 1 ? names[0] : count + ' items';
    for (const {link, href, name, title, label} of folderActions) {
        const target = new URL(href);
        for (const name of names) target.searchParams.append('file', name);
        link.href = target;
        if (name) link.dataset.name = count ? what : name;
        link.setAttribute('aria-label', count ? label.replace('this directory', () => what) : label);
        link.title = count ? link.getAttribute('aria-label') : title;
    }
}
listing.addEventListener('change', showSelection);
function select(all) {
    for (const box of listing.querySelectorAll('.select')) box.checked = all;
    showSelection();
}
selectAll.addEventListener('change', () => select(selectAll.checked));
clearSelection.addEventListener('click', () => {
    select(false);
    selectAll.focus(); // the button that had it is gone
});
showSelection();
