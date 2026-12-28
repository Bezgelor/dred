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
    let mut backups = Vec::new();
    for line in io::stdin().lock().lines() {
        let req: Value = serde_json::from_str(&line.unwrap()).unwrap();
        assert_eq!(req["protocol"], 1);
        let op = req["action"]["op"].as_str().unwrap();
        let personal = req["world"] == "personal";
        assert_eq!(personal, matches!(op, "status" | "start" | "play" | "stop" | "backup" | "restore"));
        match op {
            "start" => running = true,
            "stop" => running = false,
            "play" => {
                assert!(running);
                // The two fixture manifests with clientOnPlay must both receive
                // the selected directory. The other helper remembers it at setup.
                let receives_client = std::env::current_dir()
                    .unwrap()
                    .components()
                    .any(|c| c.as_os_str() == "nexus-forever" || c.as_os_str() == "project-demo-world");
                if receives_client {
                    let dir = std::path::Path::new(req["selected"].as_str().unwrap());
                    assert!(dir.join("WildStar64.exe").is_file());
                } else {
                    assert!(req["selected"].is_null());
                }
            }
            "backup" | "restore" => {
                assert!(!running);
                if op == "restore" {
                    assert_eq!(req["action"]["id"], 1);
                }
                backups.push(json!({"id":backups.len()+1,"time":1720000000,"size":4096}));
            }
            _ => {}
        }
        let capabilities = if personal {
            if running {
                json!(["stop", "play"])
            } else if backups.is_empty() {
                json!(["start", "backup"])
            } else {
                json!(["start", "backup", "restore"])
            }
        } else {
            json!([
                "seed",
                "create_test",
                "preview",
                "apply",
                "smoke",
                "snapshot",
                "report",
                "compare",
                "reset",
                "end_test"
            ])
        };
        let mut result = json!({
            "protocol": 1, "request": req["request"], "version": option_env!("DRED_WALK_VERSION"),
            "stage": if running { "running" } else { "stopped" },
            "message": format!("{op} acknowledged"), "capabilities": capabilities,
            "run": 9, "events": ["private path /home/fixture"],
            "results": [{"step":"character","outcome":"pass","ms":10},{"step":"gameplay","outcome":"blocked","ms":0}]
        });
        if personal && !running {
            result["points"] = json!(backups);
        }
        match op {
            "preview" => result["preview"] = json!(5),
            "snapshot" => result["points"] = json!([{"id":1,"time":1720000000,"size":64}]),
            _ => {}
        }
        println!("{result}");
    }
}
