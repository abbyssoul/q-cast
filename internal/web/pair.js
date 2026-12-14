"use strict";
const TEXT = {
  idle: "Show a PIN on the tablet to pair it with this computer.",
  starting: "Connecting to the tablet. It will show a PIN...",
  pin: "Type the PIN that the tablet shows.",
  checking: "Checking the PIN...",
  done: "Paired. The tablet is ready to use.",
};

function show({ step, text }) {
  $("message").textContent = text || TEXT[step] || "";
  $("form").hidden = step !== "pin";
  $("again").hidden = step !== "failed" && step !== "idle";
  $("cast").hidden = step !== "done";
  if (step === "pin") {
    $("pin").value = "";
    $("pin").focus();
  } else if (step === "failed") {
    $("again").focus();
  } else if (step === "done") {
    $("cast").focus();
  }
}

function stop(text) {
  show({ step: "", text });
}

async function watch(key) {
  for (let seq = 0; ;) {
    let answer;
    try {
      answer = await ask(key, "/pair/status?after=" + seq);
      if (answer.status === 403) return stop(NO_KEY);
      const status = await answer.json();
      if (status.seq !== seq) show(status);
      seq = status.seq;
    } catch {
      stop(GONE);
      seq = 0;
      await pause(2000);
    }
  }
}

function start(key) {
  if (!key) return stop(NO_KEY);
  const post = (path, body) => ask(key, path, { method: "POST", body }).catch(() => stop(GONE));
  $("form").onsubmit = event => {
    event.preventDefault();
    post("/pair/pin", $("pin").value);
  };
  $("again").onclick = () => post("/pair/start");
  $("cast").onclick = async () => {
    const answer = await post("/cast/start");
    if (answer && answer.ok) location.href = "/";
  };
  watch(key);
}

getKey().then(start, () => stop(GONE));
