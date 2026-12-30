//! Only ordinary, explicitly installed addons take part in account sync.
use super::*;
use std::collections::{BTreeMap, BTreeSet};
use std::io::Write;

type Addons = BTreeMap<String, String>;

#[derive(Serialize, Deserialize)]
struct Device {
    server: String,
    folder: PathBuf,
    token: String,
    baseline: Addons,
}

#[derive(Serialize, Deserialize)]
struct Snapshot {
    revision: u64,
    addons: Addons,
}

fn valid_code(code: &str, len: usize) -> bool {
    code.len() == len && code.bytes().all(|b| b.is_ascii_alphanumeric() || matches!(b, b'_' | b'-'))
}

fn client(server: &str) -> Result<reqwest::Client> {
    if !(server.starts_with("https://") || cfg!(test) && server.starts_with("http://127.0.0.1:")) {
        return Err(Error::Refused("Addon sync needs an HTTPS server.".into()));
    }
    Ok(reqwest::Client::builder()
        .redirect(reqwest::redirect::Policy::none())
        .timeout(std::time::Duration::from_secs(20))
        .build()?)
}

async fn request<T: serde::de::DeserializeOwned>(req: reqwest::RequestBuilder, token: &str) -> Result<T> {
    let mut response = req.bearer_auth(token).send().await?;
    match response.status().as_u16() {
        200 => {}
        401 => {
            return Err(Error::Refused(
                "Invalid or expired sync code. Disconnect and use a new code from your DRED account.".into(),
            ))
        }
        409 => {
            return Err(Error::Refused(
                "The list changed on another computer or the device limit was reached. Try syncing again.".into(),
            ))
        }
        code => return Err(Error::Server(code, "Could not sync addons.".into())),
    }
    let mut bytes = Vec::new();
    while let Some(chunk) = response.chunk().await? {
        if bytes.len() + chunk.len() > 65536 {
            return Err(Error::Unsafe("Addon list too large".into()));
        }
        bytes.extend_from_slice(&chunk);
    }
    Ok(serde_json::from_slice(&bytes)?)
}

// Start with the latest remote list. A computer joining for the first time
// contributes its own additions. Never infer a removal from a missing folder.
fn merge(remote: &Addons, local: &Addons, base: &Addons, removed: &BTreeSet<String>) -> Addons {
    let mut next = remote.clone();
    for (id, channel) in local {
        if remote.get(id) == base.get(id) && base.get(id) != Some(channel) {
            next.insert(id.clone(), channel.clone());
        }
    }
    for id in removed {
        if !local.contains_key(id) && base.contains_key(id) && remote.get(id) == base.get(id) {
            next.remove(id);
        }
    }
    next
}

impl Manager {
    fn device_file(&self) -> PathBuf {
        self.state_path.with_file_name("addon-sync.json")
    }
    pub fn sync_connected(&self) -> bool {
        self.device_file().is_file()
    }

    fn save_device(&self, device: &Device) -> Result<()> {
        let path = self.device_file();
        let temp = path.with_extension(format!("{}.tmp", nanos()));
        let mut options = fs::OpenOptions::new();
        options.write(true).create_new(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            options.mode(0o600);
        }
        let mut file = options.open(&temp)?;
        let result = file.write_all(&serde_json::to_vec(device)?).and_then(|_| file.sync_all());
        drop(file);
        if let Err(e) = result.and_then(|_| state::rename(&temp, &path)) {
            let _ = fs::remove_file(temp);
            return Err(e.into());
        }
        Ok(())
    }

    pub async fn connect_sync(&mut self, code: &str) -> Result<()> {
        if self.sync_connected() || !valid_code(code, 32) {
            return Err(Error::Refused("Use a new pairing code from Account → Addon sync.".into()));
        }
        let folder = fs::canonicalize(self.addons()?)?;
        let server = self.api.base().to_owned();
        self.state.sync_removed.clear();
        self.save()?;
        #[derive(Deserialize)]
        struct Pair {
            token: String,
        }
        let pair: Pair = request(client(&server)?.post(format!("{server}/api/v1/sync/pair")), code).await?;
        if !valid_code(&pair.token, 43) {
            return Err(Error::Unsafe("Bad sync credential".into()));
        }
        self.save_device(&Device { server, folder, token: pair.token, baseline: Addons::new() })
    }

    pub fn disconnect_sync(&mut self) -> Result<()> {
        fs::remove_file(self.device_file())?;
        self.state.sync_removed.clear();
        self.save()
    }

    fn managed(&self) -> Addons {
        self.state
            .installed
            .iter()
            .filter(|i| i.how == "installed")
            .map(|i| (i.project.clone(), i.channel.clone()))
            .collect()
    }

    // Keep a recoverable copy and all saved settings, irrespective of the
    // local preference for deleting settings on a manual uninstall.
    fn archive_synced(&mut self, id: &str) -> Result<PathBuf> {
        let addons = self.addons()?;
        let inst = self
            .state
            .get(id)
            .filter(|i| i.how == "installed")
            .ok_or_else(|| Error::Refused("Only DRED-installed addons can be synced".into()))?
            .clone();
        let dest = self.backups.with_file_name("sync-backups").join(checked(id)?).join(nanos().to_string());
        for f in &inst.folders {
            if inst.held
                || !fs::symlink_metadata(addons.join(checked(f)?))?.is_dir()
                || self.state.owner_of(f) != Some(&inst)
            {
                return Err(Error::Refused(format!("Cannot safely move {f}")));
            }
        }
        for (n, f) in inst.folders.iter().enumerate() {
            if let Err(e) = move_dir(&addons.join(f), &dest.join(f)) {
                return Err(if restore(&addons, &dest, &inst.folders[..n]) { e } else { stranded(e, &dest) });
            }
        }
        self.state.installed.retain(|i| i.project != id);
        if let Err(e) = self.save() {
            let ok = restore(&addons, &dest, &inst.folders);
            self.state.installed.push(inst);
            return Err(if ok { e } else { stranded(e, &dest) });
        }
        Ok(dest)
    }

    async fn install_synced(&mut self, id: &str, channel: &str) -> Result<Vec<String>> {
        let mut plan = Vec::new();
        self.plan(id, channel, None, &mut plan, &mut HashSet::new(), 0).await?;
        if !plan.iter().any(|(p, _, _)| p.id == id) {
            return Err(Error::Refused(format!("No matching release for {id}")));
        }
        for (p, r, _) in &plan {
            self.keys.check(r)?;
            if self.state.get(&p.id).is_some_and(|i| i.held || i.how != "installed") {
                return Err(Error::Refused(format!(
                    "{} needs a change to a held or manually installed dependency",
                    id
                )));
            }
        }
        self.carry_out(plan, &[]).await
    }

    pub async fn sync_addons(&mut self) -> Result<Vec<String>> {
        let mut device: Device = serde_json::from_slice(&fs::read(self.device_file())?)?;
        if self.api.base() != device.server || fs::canonicalize(self.addons()?)? != device.folder {
            return Err(Error::Refused(
                "The server or Addons folder changed. Disconnect and pair this computer again.".into(),
            ));
        }
        let http = client(&device.server)?;
        let url = format!("{}/api/v1/sync", device.server);
        let current: Snapshot = request(http.get(&url), &device.token).await?;
        if current.addons.len() > 500
            || current.addons.iter().any(|(id, ch)| {
                !(1..=64).contains(&id.len())
                    || id.starts_with('-')
                    || id.ends_with('-')
                    || !id.bytes().all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == b'-')
                    || !CHANNELS.contains(&ch.as_str())
            })
        {
            return Err(Error::Unsafe("Invalid addon sync list".into()));
        }
        let local = self.managed();
        let target = merge(&current.addons, &local, &device.baseline, &self.state.sync_removed);
        if target != current.addons {
            let update = Snapshot { revision: current.revision, addons: target.clone() };
            #[derive(Deserialize)]
            struct Ack {
                revision: u64,
            }
            let ack: Ack = request(http.put(&url).json(&update), &device.token).await?;
            if Some(ack.revision) != current.revision.checked_add(1) {
                return Err(Error::Unsafe("Unexpected sync revision".into()));
            }
        }
        let mut done = Vec::new();
        let mut errors = Vec::new();
        for (id, ch) in &target {
            match self.state.get(id) {
                Some(i) if i.how != "installed" || i.held || i.channel == *ch => {}
                Some(_) => match self.set_channel(id, ch) {
                    Ok(()) => done.push(format!("{id} now follows {ch}")),
                    Err(e) => errors.push(e.to_string()),
                },
                None => match self.install_synced(id, ch).await {
                    Ok(list) => done.extend(list),
                    Err(e) => errors.push(format!("{id}: {e}")),
                },
            }
        }
        // A failed restore must not be interpreted as an intentional uninstall.
        // Delay destructive changes while a dependency might still be missing.
        for id in local.keys().filter(|id| !target.contains_key(*id)) {
            if errors.is_empty() {
                match self.archive_synced(id) {
                    Ok(path) => {
                        done.push(format!("Removed {id}. Backup in {}", path.display()));
                        continue;
                    }
                    Err(e) => errors.push(e.to_string()),
                }
            }
        }
        let managed = self.managed();
        device.baseline = target;
        for (id, ch) in managed {
            if local.contains_key(&id) {
                device.baseline.entry(id).or_insert(ch);
            }
        }
        self.save_device(&device)?;
        if !self.state.sync_removed.is_empty() {
            self.state.sync_removed.clear();
            self.save()?;
        }
        if !errors.is_empty() {
            done.extend(errors);
            return Err(Error::Refused(done.join("\n")));
        }
        Ok(done)
    }
}

#[cfg(test)]
mod tests {
    use super::super::tests::{fixture, release};
    use super::*;
    use crate::archive::tests::make_zip;

    #[test]
    fn first_connection_combines_and_scans_never_delete() {
        let a = Addons::from([("one".into(), "beta".into())]);
        let b = Addons::from([("two".into(), "release".into())]);
        let empty = Addons::new();
        let none = BTreeSet::new();
        let both = merge(&a, &b, &empty, &none);
        assert_eq!(both.len(), 2);
        assert_eq!(merge(&both, &empty, &both, &none), both);
        assert_eq!(merge(&both, &a, &both, &BTreeSet::from(["two".into()])), a);
        assert_eq!(merge(&b, &both, &both, &none), b);
        let changed = Addons::from([("one".into(), "release".into())]);
        assert_eq!(merge(&changed, &a, &a, &none), changed);
        assert_eq!(merge(&a, &changed, &a, &none), changed);
        assert_eq!(merge(&changed, &a, &empty, &none), changed);
    }

    #[test]
    fn removal_archives_and_never_touches_adopted_addons() {
        let mut f = fixture();
        let data = make_zip(&[("Kit/toc.xml", b"one")]);
        let p = Project { id: "kit".into(), name: "Kit".into(), kind: "addon".into(), ..Default::default() };
        f.m.install_verified(&p, &release(&f.key, "1.0.0", &data), "release", &data).unwrap();
        f.m.state.get_mut("kit").unwrap().how = "adopted".into();
        assert!(f.m.managed().is_empty());
        assert!(f.m.archive_synced("kit").is_err());
        f.m.state.get_mut("kit").unwrap().how = "installed".into();
        let dir = f.m.archive_synced("kit").unwrap();
        assert_eq!(fs::read(dir.join("Kit/toc.xml")).unwrap(), b"one");
        assert!(!f.addons.join("Kit").exists());
        assert!(f.m.state.installed.is_empty());
    }

    #[tokio::test]
    async fn two_computers_pair_install_follow_and_remove() {
        use std::io::{BufRead, BufReader};
        use std::net::TcpListener;
        let mut a = fixture();
        let mut b = fixture();
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let zip = make_zip(&[("Kit/toc.xml", b"one")]);
        let mut r = release(&a.key, "1.0.0", &zip);
        r.file.as_mut().unwrap().url = format!("{base}/kit.zip");
        let p = Project { id: "kit".into(), name: "Kit".into(), kind: "addon".into(), ..Default::default() };
        a.m.install_verified(&p, &r, "release", &zip).unwrap();
        let worker = std::thread::spawn(move || {
            let mut snapshot = Snapshot { revision: 0, addons: Addons::new() };
            for socket in listener.incoming() {
                let mut socket = socket.unwrap();
                let mut reader = BufReader::new(&socket);
                let mut line = String::new();
                reader.read_line(&mut line).unwrap();
                let mut length = 0;
                let mut bearer = false;
                loop {
                    let mut h = String::new();
                    reader.read_line(&mut h).unwrap();
                    if h.trim().is_empty() {
                        break;
                    }
                    if let Some(n) = h.to_ascii_lowercase().strip_prefix("content-length:") {
                        length = n.trim().parse().unwrap();
                    }
                    if h.to_ascii_lowercase().starts_with("authorization: bearer ") {
                        bearer = true;
                    }
                }
                let mut body = vec![0; length];
                reader.read_exact(&mut body).unwrap();
                assert_eq!(bearer, line.contains("/api/v1/sync"));
                let data = match line.split_whitespace().nth(1).unwrap().trim_end_matches('?') {
                    "/api/v1/sync/pair" => serde_json::json!({"token":"x".repeat(43)}).to_string().into_bytes(),
                    "/api/v1/sync" => {
                        if line.starts_with("PUT ") {
                            let update: Snapshot = serde_json::from_slice(&body).unwrap();
                            assert_eq!(update.revision, snapshot.revision);
                            snapshot = update;
                            snapshot.revision += 1;
                        }
                        serde_json::to_vec(&snapshot).unwrap()
                    }
                    "/api/v1/projects/kit" => {
                        br#"{"id":"kit","kind":"addon","name":"Kit","latest":{"release":"1.0.0"}}"#.to_vec()
                    }
                    "/api/v1/projects/kit/releases/1.0.0" => serde_json::to_vec(&r).unwrap(),
                    "/kit.zip" => zip.clone(),
                    route => panic!("unexpected {route}"),
                };
                write!(socket, "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n", data.len())
                    .unwrap();
                socket.write_all(&data).unwrap();
                if snapshot.revision == 3 && line.starts_with("GET ") {
                    break;
                }
            }
        });
        for f in [&mut a, &mut b] {
            f.m.api = Client::new(&base).unwrap();
            f.m.connect_sync(&"c".repeat(32)).await.unwrap();
            f.m.sync_addons().await.unwrap();
        }
        assert_eq!(fs::read(b.addons.join("Kit/toc.xml")).unwrap(), b"one");
        b.m.set_channel("kit", "beta").unwrap();
        b.m.sync_addons().await.unwrap();
        a.m.sync_addons().await.unwrap();
        assert_eq!(a.m.state.get("kit").unwrap().channel, "beta");
        a.m.remove("kit").unwrap();
        a.m.sync_addons().await.unwrap();
        b.m.sync_addons().await.unwrap();
        assert!(!b.addons.join("Kit").exists());
        b.m.disconnect_sync().unwrap();
        assert!(!b.m.sync_connected());
        worker.join().unwrap();
    }
}
