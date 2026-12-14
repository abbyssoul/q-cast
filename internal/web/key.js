"use strict";
const $ = id => document.getElementById(id);
const pause = ms => new Promise(done => setTimeout(done, ms));
const GONE = "q-cast isn't running any more.";
const NO_KEY = "Open this page from q-cast in the top bar.";

// The address holds a code that works once. Trade it for the key, and keep the
// key for this tab so that reloading the page works.
async function getKey() {
  const code = location.hash.slice(1);
  if (code) {
    history.replaceState(null, "", location.pathname);
    const answer = await fetch("/key", { method: "POST", body: code });
    if (answer.ok) sessionStorage.setItem("key", (await answer.json()).key);
  }
  return sessionStorage.getItem("key");
}

const ask = (key, path, options = {}) =>
  fetch(path, { ...options, headers: { "X-Qcast-Key": key } });
