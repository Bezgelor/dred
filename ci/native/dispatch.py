#!/usr/bin/env python3
"""Submit DRED's native job to a trusted CircleCI project on main."""
import json
import os
import re
import sys
import urllib.request


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def main():
    project = sys.argv[1]
    if not re.fullmatch(r"gh/[a-zA-Z0-9_-]+/[a-zA-Z0-9_-]+", project):
        raise SystemExit("Expected gh/owner/project")
    inputs = json.load(sys.stdin)
    params = {k: inputs[k] for k in ("dred", "build", "token", "recipe", "version", "files")}
    params["native"] = True
    request = urllib.request.Request(
        "https://circleci.com/api/v2/project/" + project + "/pipeline",
        data=json.dumps({"branch": "main", "parameters": params}).encode(),
        headers={"Circle-Token": os.environ["DRED_CIRCLE_TOKEN"], "Content-Type": "application/json"},
    )
    with urllib.request.build_opener(NoRedirect).open(request, timeout=20) as response:
        result = json.load(response)
        if not result.get("id") or result.get("errors"):
            raise SystemExit("CircleCI rejected the job")


if __name__ == "__main__":
    main()
