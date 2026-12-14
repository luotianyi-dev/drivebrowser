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

    const labelCopy = button.dataset.labelCopy || button.textContent || 'Copy';
    const labelCopied = button.dataset.labelCopied || 'Copied';
    const labelFailed = button.dataset.labelCopyFailed || 'Copy failed';

    let timer = 0;
    button.hidden = false;
    button.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(content.textContent ?? '');
        button.textContent = labelCopied;
        clearTimeout(timer);
        timer = setTimeout(() => {
          button.textContent = labelCopy;
        }, 1600);
      } catch {
        button.textContent = labelFailed;
        clearTimeout(timer);
        timer = setTimeout(() => {
          button.textContent = labelCopy;
        }, 1600);
      }
    });
  }
})();
