const search = document.querySelector('[data-search]');

if (search) {
  const input = search.querySelector('input');
  const noResults = document.querySelector('[data-no-results]');
  const entries = Array.from(document.querySelectorAll('[data-entry]'), (row) => ({
    row,
    name: row.querySelector('[data-name]').textContent.toLowerCase(),
  }));

  input.value = '';
  input.addEventListener('input', () => {
    const query = input.value.toLowerCase();
    let found = false;
    for (const { row, name } of entries) {
      const matches = name.includes(query);
      row.hidden = !matches;
      found ||= matches;
    }
    noResults.hidden = found;
  });
  search.hidden = false;
}
