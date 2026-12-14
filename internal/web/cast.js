"use strict";
const $ = id => document.getElementById(id);
const img = $("screen");
const pause = ms => new Promise(done => setTimeout(done, ms));
let seq = 0, turn = 0, shown = null;

const say = text => { $("message").textContent = text; };

// The address holds a code that works once. Trade it for the key, and keep the
// key for this tab so that reloading the page works.
async function getKey() {
  const code = location.hash.slice(1);
  if (code) {
    history.replaceState(null, "", "/");
    const answer = await fetch("/key", { method: "POST", body: code });
    if (answer.ok) sessionStorage.setItem("key", (await answer.json()).key);
  }
  return sessionStorage.getItem("key");
}

function fit() {
  if (!img.naturalWidth) return;
  const side = turn % 180 !== 0;
  const w = side ? img.naturalHeight : img.naturalWidth;
  const h = side ? img.naturalWidth : img.naturalHeight;
  const scale = Math.min(innerWidth / w, innerHeight / h);
  img.style.width = img.naturalWidth * scale + "px";
  img.style.height = img.naturalHeight * scale + "px";
  img.style.transform = `translate(-50%, -50%) rotate(${turn}deg)`;
}

async function show(blob) {
  const url = URL.createObjectURL(blob);
  img.src = url;
  await img.decode();
  img.hidden = false;
  if (shown) URL.revokeObjectURL(shown);
  shown = url;
  fit();
}

async function watch(key) {
  for (;;) {
    let answer;
    try {
      answer = await fetch("/frame?after=" + seq, { headers: { "X-Qcast-Key": key } });
      if (answer.status === 200) {
        await show(await answer.blob());
        seq = +answer.headers.get("X-Seq");
        say("");
        continue;
      }
    } catch {
      say("q-cast isn't running any more.");
      await pause(2000);
      continue;
    }
    if (answer.status === 204) {
      say("");
    } else if (answer.status === 410) {
      img.hidden = true;
      return say("Casting has stopped. Start it again from the top bar.");
    } else if (answer.status === 403) {
      return say("Open this page from q-cast in the top bar.");
    } else {
      say(await answer.text());
      await pause(1000);
    }
  }
}

$("rotate").onclick = () => { turn = (turn + 90) % 360; fit(); };
$("full").onclick = () =>
  document.fullscreenElement ? document.exitFullscreen() : document.documentElement.requestFullscreen();
$("save").onclick = () => {
  if (!shown) return;
  const a = document.createElement("a");
  a.href = shown;
  a.download = "tablet-" + new Date().toISOString().slice(0, 19).replace(/[:T]/g, "-") + ".jpg";
  a.click();
};
addEventListener("resize", fit);

getKey().then(key => key ? watch(key) : say("Open this page from q-cast in the top bar."),
              () => say("q-cast isn't running any more."));
