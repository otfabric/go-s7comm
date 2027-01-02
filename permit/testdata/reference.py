#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""A second program for the digests of package permit.

It was written from the description in the documentation of the package and in point 8 of
ADR 0004, and shares no code with the Go one. It reads the exports in line/ and writes
reference.json, which the tests compare with. It needs Python 3.9 and nothing else.

    python3 -I permit/testdata/reference.py            writes reference.json
    python3 -I permit/testdata/reference.py --enter    enters the markers in line/ first

It checks nothing: what may not be written is a question for the Go package.
"""
import hashlib
import json
import pathlib
import re
import sys
import xml.etree.ElementTree as ET

HERE = pathlib.Path(__file__).resolve().parent
SPACE = "{http://www.siemens.com/automation/Openness/SW/Interface/v5}"

# The restrictions of ADR 0004, point 5, with the value that is none.
RESTRICTIONS = {
    "externalaccessible": "true", "externalvisible": "true", "externalwritable": "true",
    "userreadonly": "false", "hmireadonly": "false", "codereadonly": "false",
    "iswriteprotectedinas": "false", "isonlystoredinloadmemory": "false", "isknowhowprotected": "false",
}


def digest(text):
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def name(s):
    return "%d:%s" % (len(s.encode("utf-8")), s)


def quoted(s):
    """As %q of Go, for a text that can be printed."""
    for c in s:
        if not (c.isprintable() or c == "\n"):
            raise ValueError("no rule for %r" % c)
    return '"' + s.replace("\\", "\\\\").replace('"', '\\"').replace("\n", "\\n") + '"'


# A type is a tuple: ("elementary", name), ("text", name, length), ("named", name, base),
# ("system", name), ("struct", members) or ("type", name of a PLC data type). A member is
# (name, limits, type, attributes).

def parse_type(text, members):
    limits = []
    array = re.fullmatch(r"Array\[(.*)\] of (.*)", text)
    if array:
        text = array[2]
        for d in array[1].split(","):
            low, high = d.split("..")
            limits.append((int(low), int(high)))
    string = re.fullmatch(r"(W?String)(?:\[(\d+)\])?", text)
    if string:
        return limits, ("text", string[1], int(string[2] or 254))
    if text.startswith('"'):
        return limits, ("type", text.strip('"'))
    if text == "Struct":
        return limits, ("struct", members)
    return limits, ("elementary", text)


def parse_members(element):
    out = []
    for m in element.findall(SPACE + "Member"):
        limits, typ = parse_type(m.get("Datatype"), parse_members(m))
        attributes = [(a.get("Name"), a.text) for a in m.findall(SPACE + "AttributeList/*")]
        out.append((m.get("Name"), limits, typ, attributes))
    return out


class Project:
    def __init__(self, files):
        self.types, self.blocks = {}, {}
        for f in files:
            root = ET.fromstring(f.read_bytes())
            for thing in root:
                if thing.tag not in ("SW.Types.PlcStruct", "SW.Blocks.GlobalDB"):
                    continue
                attributes = {a.tag: a for a in thing.find("AttributeList")}
                members = parse_members(attributes.pop("Interface").find(SPACE + "Sections/" + SPACE + "Section"))
                rest = {k: v.text for k, v in attributes.items()}
                into = self.types if "Types" in thing.tag else self.blocks
                into[rest["Name"]] = (rest, members)

    # The digest of the names.

    def names(self, block):
        rest, members = self.blocks[block]
        return digest("s7plus-names/1\nblock %s %d %s\n%s" % (name(block), int(rest["Number"]), rest["MemoryLayout"].lower(), self.lines(members)))

    def lines(self, members):
        out = ""
        for member, limits, typ, _ in members:
            out += " ".join(["member", name(member), str(len(limits))] + ["%d..%d" % d for d in limits]) + " "
            if typ[0] == "struct":
                out += "struct " + digest(self.lines(typ[1]))
            elif typ[0] == "type":
                out += "struct " + digest(self.lines(self.types[typ[1]][1]))
            elif typ[0] == "text":
                out += "text %s %d" % (name(typ[1]), typ[2])
            elif typ[0] == "named":
                out += "named %s %s" % (name(typ[1]), name(typ[2]))
            else:
                out += "%s %s" % (typ[0], name(typ[1]))
            out += "\n"
        return out

    # The digest of the policy, without issues: a data block with one is refused.

    def policy(self, block):
        rest, members = self.blocks[block]
        text = "s7-write-policy/1\n" + restricted(rest.items())
        if "ProgrammingLanguage" in rest:
            text += "ProgrammingLanguage %s\n" % quoted(rest["ProgrammingLanguage"])
        return digest(text + self.restrictions(members))

    def restrictions(self, members):
        out = ""
        for member, _, typ, attributes in members:
            own, inner = restricted(attributes), ""
            if typ[0] == "struct":
                inner = self.restrictions(typ[1])
            elif typ[0] == "type":
                rest, of = self.types[typ[1]]
                inner = restricted(rest.items()) + self.restrictions(of)
            if own or inner:
                out += "member %s %s %s\n" % (quoted(member), quoted(own), digest(inner) if inner else "")
        return out

    def marker(self, block):
        sum = digest("s7plus-marker/1\n%s\n%s" % (self.names(block), self.policy(block)))
        return ["53375001"] + [sum[i:i + 8] for i in range(0, 32, 8)]

    def fingerprint(self, values, blocks):
        text = "s7plus-permit/1\n"
        for v in sorted(values, key=lambda s: s.encode("utf-8")):
            text += "value %s\n" % name(v)
        for b in sorted(blocks, key=lambda s: s.encode("utf-8")):
            text += "block %s %s\n" % (self.names(b), self.policy(b))
        return digest(text)


def restricted(attributes):
    lines = {"%s %s\n" % (k.lower(), quoted(v.lower())) for k, v in attributes
             if k.lower() in RESTRICTIONS and v.lower() != RESTRICTIONS[k.lower()]}
    return "".join(sorted(lines))


# The list of the tests, in the normal form of each name.
VALUES = [
    "Mixer.Speed", "Mixer.Start", "Mixer.Valve[2].Open", "Mixer.Valve[1].Position.High", "Mixer.Valve[1].Steps[-1].Low",
    "Mixer.Grid[1,-1]", 'Mixer."Größe [l]".Soll', 'Mixer."Größe [l]"."a.b".Time', "Mixer.Hold", "Tank.Level", "Tank.Limits.High",
]

# Members that no export in XML has today, for the digest alone.
OTHERS = [
    ("Mode", [], ("named", "nvtMode", "USInt"), []),
    ("Timer", [], ("system", "IEC_TIMER"), []),
    ("Modes", [(1, 3)], ("named", "nvtMode", "USInt"), []),
]


def main():
    files = sorted((HERE / "line").glob("*.xml"))
    if "--enter" in sys.argv:
        project = Project(files)
        for block in project.blocks:
            path = HERE / "line" / (block + ".xml")
            words = iter(project.marker(block))
            head, tail = path.read_text("utf-8").split('<Member Name="BindingMarker"')
            inside, rest = tail.split("</Member>", 1)
            inside = re.sub(r"16#[0-9A-F]{8}", lambda _: "16#" + next(words).upper(), inside)
            path.write_text(head + '<Member Name="BindingMarker"' + inside + "</Member>" + rest, "utf-8")
    project = Project(files)
    out = {
        "files": {f.name: hashlib.sha256(f.read_bytes()).hexdigest() for f in files},
        "blocks": {b: {"names": project.names(b), "policy": project.policy(b), "marker": project.marker(b)} for b in sorted(project.blocks)},
        "values": VALUES,
        "fingerprint": project.fingerprint(VALUES, project.blocks),
        "others": digest("s7plus-names/1\nblock 5:Other 7 standard\n" + project.lines(OTHERS)),
    }
    (HERE / "reference.json").write_text(json.dumps(out, indent=2, ensure_ascii=False) + "\n", "utf-8")


if __name__ == "__main__":
    main()
