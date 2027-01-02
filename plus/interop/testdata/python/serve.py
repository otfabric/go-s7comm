"""Run the test server of s7commplus-python until the container is stopped.

S7PLUS_CERT and S7PLUS_KEY have the certificate and its key as PEM. Without
them the server does not start TLS.

The server has a data block with every type that it can declare, and three
other blocks. It cannot declare arrays or structures. It can replay them:
S7PLUS_TYPES has a recorded reply with types, in hexadecimal, and S7PLUS_BLOCKS
the numbers of data blocks with the types they have, such as 41=92000029, or
41=92000029=Motor when the block is not to be named DB41. For some elements in them it is told where their values are.

S7PLUS_LEVEL has the protection level that the server reports. Without it the server
answers a request for the level with something else. It refuses nothing at any level.

SIGUSR1 declares Bool1 of data block 10 before Bool0, so that each has the number
that the other one had, as a changed program could. SIGUSR2 gives Int and String of it
another value.
"""

import logging
import os
import pathlib
import signal
import struct
import tempfile

from s7commplus.protocol import ProtocolVersion
from s7commplus.server import S7CommPlusServer

DEVICE = "1;6ES7 512-1DK01-0AB0 ;V2.9"

SIGNALS = {signal.SIGTERM, signal.SIGINT, signal.SIGUSR1, signal.SIGUSR2}
signal.pthread_sigmask(signal.SIG_BLOCK, SIGNALS)  # for sigwait below, in the threads of the server too

logging.basicConfig(level=logging.DEBUG, format="%(name)s %(levelname)s %(message)s")
# Without a limit a long reply is one COTP data unit, larger than the 1024 octets that the server agrees to.
LEVEL = os.environ.get("S7PLUS_LEVEL")
server = S7CommPlusServer(protocol_version=ProtocolVersion.V2, device_string=DEVICE, max_response_pdu=900,
                          protection_level=None if LEVEL is None else int(LEVEL))
MEMBERS = {
    "Bool0": ("Bool", 0, 0), "Bool1": ("Bool", 0, 1), "Byte": ("Byte", 1), "Char": ("Char", 2), "Word": ("Word", 4),
    "Int": ("Int", 6), "DWord": ("DWord", 8), "DInt": ("DInt", 12), "Real": ("Real", 16), "LReal": ("LReal", 20),
    "USInt": ("USInt", 28), "UInt": ("UInt", 30), "UDInt": ("UDInt", 32), "SInt": ("SInt", 36), "ULInt": ("ULInt", 38),
    "LInt": ("LInt", 46), "LWord": ("LWord", 54), "String": ("String", 62), "WString": ("WString", 318),
}


def values(db):
    for layout, offset, *value in (
        (">B", 0, 1), (">B", 1, 0xA5), (">c", 2, b"C"), (">H", 4, 0xBEEF), (">h", 6, -1234), (">I", 8, 0xDEADBEEF),
        (">i", 12, -123456789), (">f", 16, 3.5), (">d", 20, -2.25), (">B", 28, 200), (">H", 30, 60000), (">I", 32, 4000000000),
        (">b", 36, -5), (">Q", 38, 2**64 - 1), (">q", 46, -(2**63)), (">Q", 54, 0x123456789ABCDEF0),
        (">BB5s", 62, 254, 5, b"hello"), (">HH6s", 318, 254, 3, "w\u00e4h".encode("utf-16-be")),
    ):
        struct.pack_into(layout, db.data, offset, *value)


block = server.register_db(10, MEMBERS)
values(block)
server.register_db(11, {})  # without members
server.register_program_object(0x8A120001, 2578, "Motor", 1)
server.register_program_object(0x8A130007, 2579, "Übertrag", 7)
server.register_program_object(0x8A990001, 4711, "Other")
# Numbers of elements in the replayed types, with the type and place of the value.
SYMBOLS = {
    41: {(0x12,): ("DInt", 0, 0), (0x28, 9): ("Bool", 4, 1), (0x29, 0): ("Int", 6, 0), (0x2A, 5): ("Int", 8, 0),
         (0x2C, 8): ("Bool", 5, 0), (0x2C, 0x14): ("Bool", 5, 4), (0x2D,): ("Int", 10, 0)},
    105: {(9, 3): ("Int", 6, 0), (0xC, 5): ("DInt", 0, 0), (0xB, 1): ("Real", 12, 0), (0x16, 0xA): ("Bool", 4, 1),
          (0x18, 2, 1, 0xA): ("Word", 8, 0),
          # These two arrays have a value for every member of every element.
          **{(0x17, i, 1, 9): ("Bool", 5, 4 * (i == 1)) for i in range(3)},
          **{(0x19, i, 1, 9): ("Bool", 5, 4 * (i % 2)) for i in range(6)},
          **{(0x19, i, 1, 0xA): ("Byte", 15 - i, 0) for i in range(6)}},
}
DATA = struct.pack(">iBBhhhf", -70000, 0b10, 0b10000, -2, 12, 0x7FFE, -2.5).ljust(1024, b"\0")
for replayed in filter(None, os.environ.get("S7PLUS_BLOCKS", "").split(",")):
    number, rid, *name = replayed.split("=")
    db = server.register_symbolic_db(int(number), bytearray(DATA), int(rid, 16),
                                     bytes.fromhex(os.environ["S7PLUS_TYPES"]), SYMBOLS.get(int(number), {}))
    db.name = name[0] if name else db.name
if "S7PLUS_CERT" in os.environ:
    folder = pathlib.Path(tempfile.mkdtemp())
    (folder / "cert.pem").write_text(os.environ["S7PLUS_CERT"])
    (folder / "key.pem").write_text(os.environ["S7PLUS_KEY"])
    server.start(host="0.0.0.0", port=1102, use_tls=True,
                 tls_cert=str(folder / "cert.pem"), tls_key=str(folder / "key.pem"))
else:
    server.start(host="0.0.0.0", port=1102)
print("ready", flush=True)
while (told := signal.sigwait(SIGNALS)) in (signal.SIGUSR1, signal.SIGUSR2):
    if told == signal.SIGUSR2:
        block.write_variable("Int", struct.pack(">h", 4321))
        block.write_variable("String", struct.pack(">BB3s", 254, 3, b"bye").ljust(256, b"\0"))
        print("values changed", flush=True)
        continue
    block = server.register_db(10, {"Bool1": MEMBERS["Bool1"], **MEMBERS})  # the order gives the numbers
    values(block)
    print("members changed", flush=True)
server.stop()
