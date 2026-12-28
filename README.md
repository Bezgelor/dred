# DRED · WildStar addon manager

**Public beta for Windows, Linux and Mac (Apple silicon)**

[**Download DRED**](https://dred.bezgelor.com/get) · [Browse addons](https://dred.bezgelor.com/projects) · [Publish an addon](https://dred.bezgelor.com/projects/new) · [Report a bug](https://github.com/Bezgelor/dred/issues)

DRED is a free, open-source app for finding, installing and updating WildStar addons and native
client mods. You can browse and install without an account.

[![DRED’s Discover tab featuring WSMod, recently updated addons and the most downloaded projects](internal/web/static/app-discover.png)](https://dred.bezgelor.com/get)

## Install your first addon

1. [Get the Windows installer, Linux AppImage or Mac disk image](https://dred.bezgelor.com/get). The download page has setup instructions for each.
2. Open DRED and confirm your **Addons** folder. If you use native mods such as WSMod, also choose the game folder containing `WildStar64.exe`.
3. Open **Discover** or **Browse**, pick an addon and click **Install**. DRED puts the files in the right folder.

**My Addons** shows what’s installed, including addons you added by hand. You can turn on
automatic updates, keep an addon on a favourite version or roll back to the previous one.
When DRED itself has an update, choose **Update and restart**.

## Publish an addon

1. [Sign in](https://dred.bezgelor.com/signin) and turn on [two-step verification](https://dred.bezgelor.com/account/2fa).
2. [Create a project](https://dred.bezgelor.com/projects/new). If your code is on GitHub, paste the public repository URL to fill in the form. Add screenshots so players can see what your addon does.
3. Accept the [upload terms](https://dred.bezgelor.com/terms) and upload a ZIP containing your addon folder and its `toc.xml`. DRED reads the version from that file.

Only owners and staff can see the draft until a moderator approves the first release.
Native mods have a separate [build and review process](docs/SERVER.md#native-client-mods).

On the Client Data test branch, [use dred-tbl to create and preview a table patch](docs/CLIENT-DATA.md).
The website accepts the patch as JSON. Keep original and edited game files on your computer.

## Build and test

The desktop app uses Tauri, Rust and TypeScript. The standalone Go server
provides the website, catalogue and API. It runs independently of Bezgelor and uses SQLite by default.

With Go 1.26 or newer and Make, run these commands from the repository root.

```sh
make build   # Build the server and local sign-in stub
make lint    # Check formatting and run go vet
make test    # Run the Go tests
make e2e     # Exercise the server and Forgejo together
```

- [Run a local catalogue with test accounts](docs/SERVER.md#try-it-locally)
- [Build and test the desktop app](app/README.md)
- [Configure the server](docs/SERVER.md#configuration) · [Host your own instance](docs/HOSTING.md) · [Read API](docs/SERVER.md#read-api)
- [Specification](docs/SPEC.md) · [Dependencies](docs/DEPENDENCIES.md) · [Signing](docs/SIGNING.md)

## Licence

DRED is distributed under the [BSD 3-Clause License](LICENSE). Keep the copyright notice, licence
conditions and disclaimer when redistributing it. Dependencies and individual addons have their own licences.

The DRED and Bezgelor names and logos identify their respective projects. If you run your own instance or
distribute a modified version, use a distinct name and logo. You’re welcome to say it’s built on DRED.

DRED is an unofficial fan project. NCSOFT and Carbine Studios have no affiliation with DRED and do not endorse it.
WildStar is a trademark of NCSOFT.
