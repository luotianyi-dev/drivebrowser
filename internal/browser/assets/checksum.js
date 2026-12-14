(() => {
  if (!navigator.clipboard || typeof navigator.clipboard.writeText !== 'function') {
    return;
  }

  for (const card of document.querySelectorAll('[data-checksum]')) {
    const button = card.querySelector('[data-copy-checksum]');
    const content = card.querySelector('[data-checksum-content]');
    if (!button || !content) {
      continue;
    }

    let timer = 0;
    button.hidden = false;
    button.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(content.textContent ?? '');
        button.textContent = 'Copied';
        clearTimeout(timer);
        timer = setTimeout(() => {
          button.textContent = 'Copy';
        }, 1600);
      } catch {
        button.textContent = 'Copy failed';
        clearTimeout(timer);
        timer = setTimeout(() => {
          button.textContent = 'Copy';
        }, 1600);
      }
    });
  }
})();
