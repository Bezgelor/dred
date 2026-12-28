//! Real-time loopback test. Run this integration test alone (one process per rate).
#![cfg(all(debug_assertions, target_arch = "x86_64", any(windows, target_os = "linux")))]

use base64::{engine::general_purpose::STANDARD, Engine};
use dred_core::fingerprint::sha256_hex;
use ed25519_dalek::{Signer, SigningKey};
use std::{
    io::{BufRead, BufReader, Write},
    net::TcpListener,
    thread,
    time::{Duration, Instant},
};

#[tokio::test]
#[ignore = "up to nine minutes: DRED_TEST_MBPS=2 or 5"]
async fn slow_runtime() {
    let rate: usize = std::env::var("DRED_TEST_MBPS").unwrap().parse().unwrap();
    assert!(matches!(rate, 2 | 5));
    let (size, target) = if cfg!(windows) { (133_481_442, "windows-x86_64") } else { (62_120_899, "linux-x86_64") };
    let body = vec![0x37; size];
    let digest = sha256_hex(&body);
    let doc = serde_json::to_vec(&serde_json::json!({
        "protocol":1, "target":target, "version":"1.2.11", "min_dred":"0.2.0", "client_build":16042,
        "helper_size":size, "helper_sha256":digest
    }))
    .unwrap();
    let key = SigningKey::from_bytes(&[42; 32]);
    let sig = key.sign(&doc).to_bytes();
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    std::env::set_var("DRED_DEV_RUNTIME_FEED", format!("http://{}", listener.local_addr().unwrap()));
    std::env::set_var("DRED_DEV_RUNTIME_PUBLIC_KEY", STANDARD.encode(key.verifying_key().to_bytes()));
    thread::spawn(move || {
        for socket in listener.incoming() {
            let mut socket = socket.unwrap();
            let mut input = BufReader::new(socket.try_clone().unwrap()).lines().map(Result::unwrap);
            let request = input.next().unwrap();
            let mut start = 0;
            for line in input.take_while(|line| !line.is_empty()) {
                if let Some(offset) = line.to_ascii_lowercase().strip_prefix("range: bytes=") {
                    start = offset.trim_end_matches('-').parse::<usize>().unwrap();
                }
            }
            let path = request.split_whitespace().nth(1).unwrap();
            let data = match path.rsplit('/').next().unwrap() {
                "manifest.json" => doc.as_slice(),
                "manifest.sig" => sig.as_slice(),
                _ => &body[start..],
            };
            let status = if start == 0 {
                "200 OK".to_owned()
            } else {
                format!("206 Partial Content\r\nContent-Range: bytes {start}-{}/{size}", size - 1)
            };
            write!(socket, "HTTP/1.1 {status}\r\nContent-Length: {}\r\nConnection: close\r\n\r\n", data.len()).unwrap();
            let clock = Instant::now();
            let mut sent = 0;
            for chunk in data.chunks(16384) {
                sent += chunk.len();
                let due = Duration::from_secs_f64(sent as f64 / (rate * 125000) as f64);
                thread::sleep(due.saturating_sub(clock.elapsed()));
                if socket.write_all(chunk).is_err() {
                    break;
                }
            }
        }
    });
    let dir = tempfile::tempdir().unwrap();
    let server = serde_json::from_str::<dred_core::plugins::Manifest>(include_str!(
        "../../../scripts/plugins/legacy/bezgelor-server.json"
    ))
    .unwrap()
    .server()
    .unwrap();
    let offer = server.offer().await.unwrap();
    let begin = Instant::now();
    let result = server.install(dir.path(), offer).await;
    println!("{target} {size} bytes at {rate} Mbps in {:?}: {result:?}", begin.elapsed());
    if result.is_err() {
        assert!(!dir.path().join("runtime").exists());
    }
    result.unwrap();
    assert!(begin.elapsed().as_secs_f64() >= size as f64 / (rate * 125000) as f64);
    let file = dir.path().join("runtime").join(format!("bezgelor-local{}", std::env::consts::EXE_SUFFIX));
    assert_eq!(sha256_hex(&std::fs::read(file).unwrap()), digest);
}
