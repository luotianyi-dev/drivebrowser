(() => {
  const table = document.querySelector('[data-directory-table]');
  if (!table) {
    return;
  }

  const tbody = table.tBodies[0] || table.querySelector('tbody');
  if (!tbody) {
    return;
  }

  const buttons = Array.from(table.querySelectorAll('button[data-sort]'));
  const items = Array.from(tbody.querySelectorAll('tr[data-entry]'), (row) => ({
    row,
    isFolder: row.dataset.type === 'folder',
    name: row.dataset.name ?? '',
    size: row.dataset.size === '' || row.dataset.size === undefined ? null : BigInt(row.dataset.size),
  }));

  let currentColumn = 'name';
  let currentDescending = false;

  const isDigit = (code) => code >= 48 && code <= 57;

  const digitEnd = (value, start) => {
    let i = start;
    while (i < value.length && isDigit(value.charCodeAt(i))) {
      i += 1;
    }
    return i;
  };

  const compareNames = (left, right) => {
    const a = left.toLowerCase();
    const b = right.toLowerCase();
    let ia = 0;
    let ib = 0;

    while (ia < a.length && ib < b.length) {
      const ca = a.charCodeAt(ia);
      const cb = b.charCodeAt(ib);
      if (isDigit(ca) && isDigit(cb)) {
        const endA = digitEnd(a, ia);
        const endB = digitEnd(b, ib);
        const az = a.slice(ia, endA).replace(/^0+/, '');
        const bz = b.slice(ib, endB).replace(/^0+/, '');
        if (az.length !== bz.length) {
          return az.length < bz.length ? -1 : 1;
        }
        if (az !== bz) {
          return az < bz ? -1 : 1;
        }
        ia = endA;
        ib = endB;
        continue;
      }
      if (ca !== cb) {
        return ca < cb ? -1 : 1;
      }
      ia += 1;
      ib += 1;
    }

    const remA = a.length - ia;
    const remB = b.length - ib;
    if (remA !== remB) {
      return remA < remB ? -1 : 1;
    }
    if (left === right) {
      return 0;
    }
    return left < right ? -1 : 1;
  };

  const sortRows = (column, descending) => {
    items.sort((a, b) => {
      if (a.isFolder !== b.isFolder) {
        return a.isFolder ? -1 : 1;
      }
      if (column === 'size') {
        if (a.size === null && b.size !== null) {
          return 1;
        }
        if (a.size !== null && b.size === null) {
          return -1;
        }
        if (a.size !== null && b.size !== null && a.size !== b.size) {
          const cmp = a.size < b.size ? -1 : 1;
          return descending ? -cmp : cmp;
        }
        return compareNames(a.name, b.name);
      }
      const cmp = compareNames(a.name, b.name);
      return descending ? -cmp : cmp;
    });

    const fragment = document.createDocumentFragment();
    for (const item of items) {
      fragment.appendChild(item.row);
    }
    tbody.appendChild(fragment);

    for (const button of buttons) {
      const th = button.closest('th');
      if (!th) {
        continue;
      }
      if (button.dataset.sort === column) {
        th.setAttribute('aria-sort', descending ? 'descending' : 'ascending');
      } else {
        th.setAttribute('aria-sort', 'none');
      }
    }

    currentColumn = column;
    currentDescending = descending;
  };

  const hashPattern = /^#SORT:(NAME|SIZE):(ASC|DESC)$/i;

  const applyHash = () => {
    const match = hashPattern.exec(window.location.hash);
    if (!match) {
      return;
    }
    const column = match[1].toLowerCase();
    const descending = match[2].toUpperCase() === 'DESC';
    sortRows(column, descending);
  };

  for (const button of buttons) {
    button.addEventListener('click', () => {
      const column = button.dataset.sort;
      const descending = currentColumn === column && !currentDescending;
      sortRows(column, descending);
      const nextHash = `#SORT:${column.toUpperCase()}:${descending ? 'DESC' : 'ASC'}`;
      history.replaceState(null, '', window.location.pathname + window.location.search + nextHash);
    });
  }

  applyHash();
  window.addEventListener('hashchange', applyHash);
})();
