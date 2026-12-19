import os
import unittest
from unittest.mock import patch

import httpx

from pezmax_agent.http import normalize_no_proxy_environment, normalize_no_proxy_value


class ProxyBypassEnvironmentTests(unittest.TestCase):
    def test_only_ipv6_no_proxy_exceptions_are_removed(self):
        self.assertEqual(
            normalize_no_proxy_value(" localhost,127.0.0.1,::1,[::1],.internal.example,10.0.0.0/8,example.com:8443 "),
            "localhost,127.0.0.1,.internal.example,10.0.0.0/8,example.com:8443",
        )
        self.assertEqual(normalize_no_proxy_value("::,fe80::1%eth0,[fe80::1]:8080"), "")

    def test_normalization_keeps_http_proxy_and_lets_httpx_construct_a_client(self):
        with patch.dict(os.environ, {
            "HTTP_PROXY": "http://127.0.0.1:7897",
            "HTTPS_PROXY": "http://127.0.0.1:7897",
            "NO_PROXY": "localhost,127.0.0.1,::1,[::1]",
            "no_proxy": "localhost,127.0.0.1,::1,[::1]",
        }, clear=False):
            self.assertTrue(normalize_no_proxy_environment())
            for key in os.environ:
                if key.lower() == "no_proxy":
                    self.assertEqual(os.environ[key], "localhost,127.0.0.1")
            self.assertEqual(os.environ["HTTP_PROXY"], "http://127.0.0.1:7897")
            # httpx 0.28.1 used to raise httpx.InvalidURL("Invalid port: ':1]'")
            # at this point, before sending a request. Construction must work.
            client = httpx.Client(follow_redirects=False)
            client.close()


if __name__ == "__main__":
    unittest.main()
