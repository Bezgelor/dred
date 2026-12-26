#!/usr/bin/env node
// A pipe peer for the Linux desktop walk. No database or game required.
if (process.argv[2] === "--prepare-update") {
  require("node:fs").readFileSync(0);
  console.log("prepared-v1");
  process.exit(0);
}
const rl = require("node:readline").createInterface({input: process.stdin});
let running = false;
rl.on("line", line => {
  const {protocol, request, action, world} = JSON.parse(line);
  if (protocol !== 1) process.exit(1);
  const personal = world === "personal";
  const op = action.op;
  if (personal !== ["status", "start", "stop", "backup"].includes(op)) process.exit(2);
  if (op === "start") running = true;
  if (op === "stop") running = false;
  const capabilities = personal ? [running ? "stop" : "start", "backup"] :
    ["seed", "create_test", "preview", "apply", "smoke", "snapshot", "report", "compare", "reset", "end_test"];
  const result = {protocol, request, version: "1.2.9", stage: running ? "running" : "stopped",
    message: op + " acknowledged", capabilities, run: 9, events: ["private path /home/fixture"],
    results: [{step:"character",outcome:"pass",ms:10},{step:"gameplay",outcome:"blocked",ms:0}]};
  if (op === "preview") result.preview = 5;
  if (op === "snapshot") result.points = [{id:1, time:1720000000, size:64}];
  console.log(JSON.stringify(result));
});
