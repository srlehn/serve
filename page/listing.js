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
