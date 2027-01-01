import { test } from "node:test";
import assert from "node:assert/strict";
import { relativeCheck } from "../ui/js/check-time.js";

test("last check ages in minutes and hours, then local calendar days", () => {
  const now = new Date(2027, 0, 1, 10, 30).getTime();
  for (const [age, label] of [[0, "Just now"], [59, "Just now"], [60, "1 min ago"],
    [3599, "59 min ago"], [3600, "1 hr ago"], [7200, "2 hr ago"], [43200, "Yesterday"], [172800, "2 days ago"]]) {
    assert.equal(relativeCheck(now - age * 1000, now), label);
  }
});
