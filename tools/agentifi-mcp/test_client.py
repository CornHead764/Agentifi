"""Which requests the client refuses to make for a model.

    python3 -m unittest discover -s tools/agentifi-mcp
"""

from __future__ import annotations

import os
import sys
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import client  # noqa: E402

ROUTES = [
    {"method": "GET", "path": "/spaces", "denied": False},
    {"method": "POST", "path": "/spaces", "denied": True},
    {"method": "POST", "path": "/spaces/{space_id}/members", "denied": True},
    {"method": "GET", "path": "/accounts", "denied": False},
]


class DeniedRoutes(unittest.TestCase):
    def setUp(self) -> None:
        self.api = client.AgentifiClient.__new__(client.AgentifiClient)
        self.api.config = mock.Mock(write=True)
        self.api._denied = [(one["method"], one["path"]) for one in ROUTES if one["denied"]]

    def test_a_denied_change_is_refused_and_its_read_is_not(self) -> None:
        self.api._refuse("GET", "/spaces")
        self.api._refuse("GET", "/accounts")
        for path in ("/spaces", "/api/spaces/00000000-0000-0000-0000-00000000000a/members"):
            with self.assertRaises(client.AgentifiError):
                self.api._refuse("POST", path)


if __name__ == "__main__":
    unittest.main()
