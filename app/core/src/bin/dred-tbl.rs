//! Compare extracted files locally. Never write to either input or the game.
use dred_core::client_data::{generate_patch, preview_patch, MAX_PATCH, MAX_TABLE};
use std::{
    env,
    fs::File,
    io::{Read, Write},
    path::Path,
};

const USAGE: &str = "Usage:
  dred-tbl ORIGINAL.tbl EDITED.tbl PATCH.json
  dred-tbl --preview ORIGINAL.tbl PATCH.json PREVIEW.tbl

Use extracted build 16042 files. Output must be a new file.";

fn read(path: &Path, limit: usize) -> std::io::Result<Vec<u8>> {
    let mut data = Vec::new();
    File::open(path)?.take(limit as u64 + 1).read_to_end(&mut data)?;
    Ok(data)
}

fn run() -> Result<(), Box<dyn std::error::Error>> {
    let args = env::args_os().skip(1).collect::<Vec<_>>();
    let (preview, original, other, output) = match args.as_slice() {
        [flag] if flag == "--help" || flag == "-h" => {
            println!("{USAGE}");
            return Ok(());
        }
        [a, b, c] => (false, a, b, c),
        [flag, a, b, c] if flag == "--preview" => (true, a, b, c),
        _ => return Err(USAGE.into()),
    };
    let original = read(Path::new(original), MAX_TABLE)?;
    let other = read(Path::new(other), if preview { MAX_PATCH } else { MAX_TABLE })?;
    let bytes = if preview { preview_patch(&original, &other)? } else { generate_patch(&original, &other)? };
    let output = Path::new(output);
    let mut out = File::create_new(output)?;
    out.write_all(&bytes)?;
    out.sync_all()?;
    if preview {
        println!("Wrote {} for local testing. Keep this game table private.", output.display());
    } else {
        println!("Verified all rows. Review {} before submitting it as Client Data.", output.display());
    }
    Ok(())
}

fn main() {
    if let Err(e) = run() {
        eprintln!("dred-tbl: {e}");
        std::process::exit(1);
    }
}
