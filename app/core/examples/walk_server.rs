//! Native pipe peer for the desktop walkthrough on Windows and Linux.
//! No database or game required. Built twice to exercise a signed upgrade.
use serde_json::{json, Value};
use std::io::{self, BufRead};

fn main() {
    if std::env::args().nth(1).as_deref() == Some("--prepare-update") {
        let _: String = serde_json::from_reader(io::stdin()).unwrap();
        println!("prepared-v1");
        return;
    }
    let mut running = false;
    for line in io::stdin().lock().lines() {
        let req: Value = serde_json::from_str(&line.unwrap()).unwrap();
        assert_eq!(req["protocol"], 1);
        let op = req["action"]["op"].as_str().unwrap();
        let personal = req["world"] == "personal";
        assert_eq!(personal, matches!(op, "status" | "start" | "stop" | "backup"));
        match op {
            "start" => running = true,
            "stop" => running = false,
            _ => {}
        }
        let capabilities = if personal {
            json!([if running { "stop" } else { "start" }, "backup"])
        } else {
            json!(["seed", "create_test", "preview", "apply", "smoke", "snapshot", "report", "compare", "reset", "end_test"])
        };
        let mut result = json!({
            "protocol": 1, "request": req["request"], "version": option_env!("DRED_WALK_VERSION"),
            "stage": if running { "running" } else { "stopped" },
            "message": format!("{op} acknowledged"), "capabilities": capabilities,
            "run": 9, "events": ["private path /home/fixture"],
            "results": [{"step":"character","outcome":"pass","ms":10},{"step":"gameplay","outcome":"blocked","ms":0}]
        });
        match op {
            "preview" => result["preview"] = json!(5),
            "snapshot" => result["points"] = json!([{"id":1,"time":1720000000,"size":64}]),
            _ => {}
        }
        println!("{result}");
    }
}
