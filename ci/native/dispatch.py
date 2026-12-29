#!/usr/bin/env python3
"""Submit DRED's native job to a trusted GitHub repository's workflow on main."""
import json
import os
import re
import sys
import urllib.request


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def main():
    repository = sys.argv[1]
    if not re.fullmatch(r"[a-zA-Z0-9_-]+/[a-zA-Z0-9_.-]+", repository):
        raise SystemExit("Expected owner/repository")
    inputs = json.load(sys.stdin)
    if set(inputs) != {"build", "recipe", "version", "files"}:
        raise SystemExit("Expected public build parameters only. Configure forge.actions.")
    request = urllib.request.Request(
        "https://api.github.com/repos/" + repository + "/actions/workflows/native-mod.yml/dispatches",
        data=json.dumps({"ref": "main", "inputs": inputs, "return_run_details": True}).encode(),
        headers={
            "Authorization": "Bearer " + os.environ["DRED_ACTIONS_TOKEN"],
            "Accept": "application/vnd.github+json",
            "Content-Type": "application/json",
            "User-Agent": "dred-dispatch",
            "X-GitHub-Api-Version": "2022-11-28",
        },
    )
    with urllib.request.build_opener(NoRedirect).open(request, timeout=20) as response:
        run = json.load(response).get("workflow_run_id")
        if type(run) is not int or run <= 0:
            raise SystemExit("GitHub did not return a run ID")
        print(run)


if __name__ == "__main__":
    main()
