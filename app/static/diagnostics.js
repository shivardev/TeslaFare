async function loadDiagnostics() {
  const response = await apiFetch('/api/debug/prices', {cache:'no-store'});
  if (!response.ok) throw Error('Could not load pricing diagnostics');
  const {rows} = await response.json();
  document.querySelector('.debug-count').textContent = rows.length + (rows.length === 1 ? ' station' : ' stations');
  document.querySelector('.debug-zero').hidden = !!rows.length;
  document.querySelector('.debug-table-wrap').hidden = !rows.length;
  const body = document.querySelector('tbody');
  function add(parent, tag, text, className) {
    const el = document.createElement(tag);
    if (className) el.className = className;
    if (text != null) el.textContent = text;
    parent.append(el);
    return el;
  }
  for (const row of rows) {
    const tr = body.insertRow();
    add(add(tr,'td',null,'debug-station'),'strong',row.station_name);
    const badge = add(add(tr,'td'),'span',null,'debug-status '+row.status.toLowerCase());
    add(badge,'i');
    badge.append(row.status);
    const date = new Date(row.fetched_at);
    const time = add(add(tr,'td',null,'debug-date'),'time',date.toLocaleString());
    time.dateTime = row.fetched_at;
    const link = add(add(tr,'td'),'a','Open Tesla ↗','source-link');
    if (/^https?:\/\//.test(row.tesla_url)) link.href = row.tesla_url;
    link.target = '_blank';
    link.rel = 'noopener noreferrer';
    const cell = add(tr,'td',null,'debug-response');
    if (row.error) add(cell,'div',row.error,'debug-error');
    if (row.schedule) {
      const details = add(cell,'details');
      add(details,'summary','View pricing payload');
      add(details,'pre',row.schedule);
    } else if (!row.error) add(cell,'span','No response data','debug-empty');
  }
}
loadDiagnostics().catch(error => { document.querySelector('.debug-count').textContent = error.message; });
