// A Pages build sets this meta tag. The original server uses its own origin.
const apiOrigin = new URL(document.querySelector('meta[name="teslafare-api"]')?.content || location.origin).origin;
function apiURL(path) {
  const url = new URL(path, apiOrigin);
  if (url.origin !== apiOrigin) throw Error('Unexpected API host');
  return url.href;
}
function apiFetch(path, options) {
  return fetch(apiURL(path), options);
}
