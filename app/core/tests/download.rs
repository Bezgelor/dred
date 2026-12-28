//! A broken connection is recoverable. A broken promise about the bytes isn't.
use dred_core::{
    api::{Client, FileRef},
    fingerprint::sha256_hex,
};
use std::{
    io::{BufRead, BufReader, Write},
    net::TcpListener,
    thread,
};

const CUT: &str = "200 OK\r\nContent-Length: 6\r\nETag: \"one\"\r\n\r\nabc";
const REST: &str = "206 Partial Content\r\nContent-Range: bytes 3-5/6\r\nContent-Length: 3\r\nETag: \"one\"\r\n\r\ndef";

async fn download(replies: Vec<&'static str>) -> (Result<Vec<u8>, String>, Vec<String>) {
    serve(replies, false).await
}

async fn serve(replies: Vec<&'static str>, stall: bool) -> (Result<Vec<u8>, String>, Vec<String>) {
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let addr = listener.local_addr().unwrap();
    let server = thread::spawn(move || {
        let mut requests = Vec::new();
        for reply in replies {
            let (mut socket, _) = listener.accept().unwrap();
            let mut headers = String::new();
            for line in BufReader::new(&socket).lines() {
                let line = line.unwrap();
                if line.is_empty() {
                    break;
                }
                headers.push_str(&line.to_lowercase());
                headers.push('\n');
            }
            if headers.is_empty() {
                break;
            }
            requests.push(headers);
            write!(socket, "HTTP/1.1 {reply}").unwrap();
            if stall && requests.len() == 1 {
                // Leave this socket open past the actual inactivity limit.
                thread::spawn(move || {
                    thread::sleep(std::time::Duration::from_secs(45));
                    drop(socket);
                });
            }
        }
        requests
    });
    let file =
        FileRef { name: "fixture".into(), url: format!("{base}/file?private"), size: 6, sha256: sha256_hex(b"abcdef") };
    let result = Client::new(&base).unwrap().download(&file).await.map_err(|e| e.to_string());
    drop(std::net::TcpStream::connect(addr));
    (result, server.join().unwrap())
}

#[tokio::test]
async fn resumes_after_a_cut() {
    let (result, requests) = download(vec![CUT, REST]).await;
    assert_eq!(result.unwrap(), b"abcdef");
    assert!(requests[0].contains("accept-encoding: identity\n"));
    assert!(!requests[0].contains("range:"));
    assert!(requests[1].contains("range: bytes=3-\n"));
    assert!(requests[1].contains("if-range: \"one\"\n"));
}

#[tokio::test]
async fn no_ranges_restarts_without_appending() {
    let (result, _) = download(vec![CUT, "200 OK\r\nContent-Length: 6\r\n\r\nabcdef"]).await;
    assert_eq!(result.unwrap(), b"abcdef");
}

#[tokio::test]
async fn rejects_changes_even_at_the_same_size_and_wrong_ranges_even_with_the_right_bytes() {
    for bad in [
        "206 Partial Content\r\nContent-Range: bytes 3-5/6\r\nETag: \"two\"\r\n\r\ndef",
        "206 Partial Content\r\nContent-Range: bytes 2-4/6\r\n\r\ndef",
        "206 Partial Content\r\nContent-Range: bytes 3-5/7\r\n\r\ndef",
        "206 Partial Content\r\n\r\ndef",
        "206 Partial Content\r\nContent-Range: bytes 3-5/6\r\n\r\nxyz",
        "200 OK\r\nContent-Length: 6\r\n\r\nuvwxyz",
    ] {
        let (result, _) = download(vec![CUT, bad]).await;
        assert!(result.unwrap_err().contains("This file wasn't installed"), "{bad}");
    }
}

#[tokio::test]
async fn retries_are_bounded_and_errors_are_safe_to_export() {
    let (result, requests) = download(vec!["503 Busy\r\n\r\nprivate"; 4]).await;
    let error = result.unwrap_err();
    assert_eq!(requests.len(), 4);
    for detail in ["503", "4 attempts", "Activity", "Export log"] {
        assert!(error.contains(detail), "{error}");
    }
    assert!(!error.contains("private"));
}

#[tokio::test]
#[ignore = "uses the real 30-second stall timeout"]
async fn idle_body_times_out_and_resumes() {
    let start = std::time::Instant::now();
    let (result, requests) = serve(vec![CUT, REST], true).await;
    assert_eq!(result.unwrap(), b"abcdef");
    assert!((30..44).contains(&start.elapsed().as_secs()));
    assert!(requests[1].contains("range: bytes=3-\n"));
}

#[tokio::test]
async fn a_digest_alone_is_enough_to_check_resumed_bytes() {
    let first = "200 OK\r\nContent-Length: 6\r\n\r\nabc";
    let (result, requests) =
        download(vec![first, "206 Partial Content\r\nContent-Range: bytes 3-5/6\r\n\r\ndef"]).await;
    assert_eq!(result.unwrap(), b"abcdef");
    assert!(!requests[1].contains("if-range"));
    let (result, _) = download(vec![first, "206 Partial Content\r\nContent-Range: bytes 3-5/6\r\n\r\nxyz"]).await;
    assert!(result.unwrap_err().contains("SHA-256"));
}

#[tokio::test]
async fn repeated_cuts_only_request_whats_missing_and_never_return_partial_data() {
    let replies = vec![
        CUT,
        "206 Partial Content\r\nContent-Range: bytes 3-5/6\r\nETag: \"one\"\r\n\r\nd",
        "206 Partial Content\r\nContent-Range: bytes 4-5/6\r\nETag: \"one\"\r\n\r\ne",
        "206 Partial Content\r\nContent-Range: bytes 5-5/6\r\nETag: \"one\"\r\n\r\n",
    ];
    let (result, requests) = download(replies).await;
    assert!(result.unwrap_err().contains("4 attempts"));
    assert_eq!(requests.len(), 4);
    for (req, start) in requests[1..].iter().zip(3..6) {
        assert!(req.contains(&format!("range: bytes={start}-\n")));
    }
}

#[tokio::test]
async fn invalid_sizes_and_encodings_fail_before_install() {
    for reply in [
        "200 OK\r\nContent-Length: 5\r\n\r\nabcde",
        "200 OK\r\nContent-Length: 7\r\n\r\nabcdefg",
        "200 OK\r\n\r\nabcdefg",
        "200 OK\r\nContent-Encoding: gzip\r\n\r\nabcdef",
        "206 Partial Content\r\nContent-Range: bytes 0-5/6\r\n\r\nabcdef",
    ] {
        let (result, _) = download(vec![reply]).await;
        assert!(result.unwrap_err().contains("This file wasn't installed"), "{reply}");
    }
}
