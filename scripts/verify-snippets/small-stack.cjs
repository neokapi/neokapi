// Starts kapi-cli.wasm on this thread and exits. command-surface-smoke.ts runs
// it with `node --stack-size=…`, because a Go call nests on the browser's own
// stack and a Web Worker has little of it. Package set-up that goes deep (a
// regular expression with a bounded repeat in the hundreds, say) ends the
// engine there before it can read anything.
//
// Exit codes: 0 started, 1 the engine did not start. Any other means Node
// itself could not run on the stack it was given.
const fs = require("node:fs");
const path = require("node:path");

const wasmDir = path.resolve(__dirname, "../../web/static/wasm");
const end = (code, text) => {
  fs.writeSync(1, text + "\n");
  process.reallyExit(code);
};

require(path.join(wasmDir, "wasm_exec.js"));
globalThis.__kapiCliReady = () => end(0, "started");
const go = new Go();
WebAssembly.instantiate(fs.readFileSync(path.join(wasmDir, "kapi-cli.wasm")), go.importObject)
  .then(({ instance }) => go.run(instance))
  .then(
    () => end(1, "the engine exited before it was ready"),
    (e) => end(1, String(e)),
  );
