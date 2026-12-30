"""Run the test server of s7commplus-python until the container is stopped.

S7PLUS_CERT and S7PLUS_KEY have the certificate and its key as PEM. Without
them the server does not start TLS.
"""

import logging
import os
import pathlib
import signal
import tempfile

from s7commplus.protocol import ProtocolVersion
from s7commplus.server import S7CommPlusServer

DEVICE = "1;6ES7 512-1DK01-0AB0 ;V2.9"

logging.basicConfig(level=logging.DEBUG, format="%(name)s %(levelname)s %(message)s")
server = S7CommPlusServer(protocol_version=ProtocolVersion.V2, device_string=DEVICE)
if "S7PLUS_CERT" in os.environ:
    folder = pathlib.Path(tempfile.mkdtemp())
    (folder / "cert.pem").write_text(os.environ["S7PLUS_CERT"])
    (folder / "key.pem").write_text(os.environ["S7PLUS_KEY"])
    server.start(host="0.0.0.0", port=1102, use_tls=True,
                 tls_cert=str(folder / "cert.pem"), tls_key=str(folder / "key.pem"))
else:
    server.start(host="0.0.0.0", port=1102)
print("ready", flush=True)
signal.sigwait({signal.SIGTERM, signal.SIGINT})
server.stop()
