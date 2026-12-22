"""Exercise the CircleCI API boundary offline with python3 -B ci/native/test_dispatch.py."""
import contextlib
import io
import json
import os
import sys
import unittest
from unittest.mock import patch

import dispatch


class DispatchTest(unittest.TestCase):
    def test_parameters(self):
        inputs = {"build": "42", "recipe": "meson-mingw64", "version": "1.0.0", "files": "version.dll"}
        run = "12345678-1234-1234-1234-123456789012"
        for extra in ({}, {"token": "private"}, {"dred": "https://example.org"}):
            with self.subTest(extra=extra), patch.object(sys, "argv", ["dispatch", "gh/example/dred"]), \
                    patch.object(sys, "stdin", io.StringIO(json.dumps({**inputs, **extra}))), \
                    patch.dict(os.environ, DRED_CIRCLE_TOKEN="server-only"), \
                    patch("urllib.request.build_opener") as opener, \
                    contextlib.redirect_stdout(io.StringIO()) as out:
                if extra:
                    with self.assertRaises(SystemExit):
                        dispatch.main()
                    opener.assert_not_called()
                    continue
                send = opener.return_value.open
                send.return_value.__enter__.return_value = io.StringIO(json.dumps({"id": run}))
                dispatch.main()
                request = send.call_args.args[0]
                self.assertEqual(json.loads(request.data), {"branch": "main", "parameters": {**inputs, "native": True}})
                self.assertEqual(out.getvalue(), run + "\n")


if __name__ == "__main__":
    unittest.main()
