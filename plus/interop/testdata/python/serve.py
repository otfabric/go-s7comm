"""Run the test server of s7commplus-python until the container is stopped.

S7PLUS_CERT and S7PLUS_KEY have the certificate and its key as PEM. Without
them the server does not start TLS.

The server has a data block with every type that it can declare, and three
other blocks. It cannot declare arrays or structures. It can replay them:
S7PLUS_TYPES has a recorded reply with types, in hexadecimal, and S7PLUS_BLOCKS
the numbers of data blocks with the types they have, such as 41=92000029.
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
# Without a limit a long reply is one COTP data unit, larger than the 1024 octets that the server agrees to.
server = S7CommPlusServer(protocol_version=ProtocolVersion.V2, device_string=DEVICE, max_response_pdu=900)
server.register_db(10, {
    "Bool0": ("Bool", 0, 0), "Bool1": ("Bool", 0, 1), "Byte": ("Byte", 1), "Char": ("Char", 2), "Word": ("Word", 4),
    "Int": ("Int", 6), "DWord": ("DWord", 8), "DInt": ("DInt", 12), "Real": ("Real", 16), "LReal": ("LReal", 20),
    "USInt": ("USInt", 28), "UInt": ("UInt", 30), "UDInt": ("UDInt", 32), "SInt": ("SInt", 36), "ULInt": ("ULInt", 38),
    "LInt": ("LInt", 46), "LWord": ("LWord", 54), "String": ("String", 62), "WString": ("WString", 318),
})
server.register_db(11, {})  # without members
server.register_program_object(0x8A120001, 2578, "Motor", 1)
server.register_program_object(0x8A130007, 2579, "Übertrag", 7)
server.register_program_object(0x8A990001, 4711, "Other")
for block in filter(None, os.environ.get("S7PLUS_BLOCKS", "").split(",")):
    number, rid = block.split("=")
    server.register_symbolic_db(int(number), bytearray(1024), int(rid, 16), bytes.fromhex(os.environ["S7PLUS_TYPES"]), {})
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
