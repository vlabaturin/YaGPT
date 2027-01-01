#!/usr/bin/env python3
"""Exercise the local discovery window using only a simulated dbus-send."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).with_name("bluetooth.sh").resolve()
MOCK = """#!/usr/bin/env python3
from pathlib import Path
import json,sys,os
p=Path("adapter.json")
state=json.loads(p.read_text())
assert sys.argv[1:6]==["--system","--print-reply","--reply-timeout=2500","--dest=org.bluez","/org/bluez/hci0"]
assert sys.argv[7]=="string:org.bluez.Adapter1"
key=sys.argv[8].split(":")[1]
if sys.argv[6]=="org.freedesktop.DBus.Properties.Get":
    assert len(sys.argv)==9
    print("method return time=1")
    print("   variant       ",state[key].replace(":"," "))
else:
    assert sys.argv[6]=="org.freedesktop.DBus.Properties.Set"
    assert key in ("Discoverable","DiscoverableTimeout")
    _,kind,value=sys.argv[9].split(":")
    if os.getenv("FAIL")=="timeout" and key=="DiscoverableTimeout": sys.exit(1)
    if os.getenv("FAIL")=="enable" and value=="true": sys.exit(1)
    if value=="true": assert state["DiscoverableTimeout"]=="uint32:60"
    with open("writes","a") as f: print(key,value,file=f)
    state[key]=kind+":"+value
    p.write_text(json.dumps(state))
"""
class BluetoothTest(unittest.TestCase):
    def simulate(self, arg="visible", fail="", **changes):
        with tempfile.TemporaryDirectory() as work:
            folder=Path(work)
            for name, body in (("dbus-send",MOCK),("sleep",'#!/bin/sh\ntest "$1" = 60\n')):
                f=folder/name
                f.write_text(body)
                f.chmod(0o700)
            adapter=folder/"adapter.json"
            initial=dict(Powered="boolean:true",Pairable="boolean:false",
                         Discoverable="boolean:false",DiscoverableTimeout="uint32:0")
            initial.update(changes)
            adapter.write_text(json.dumps(initial))
            result=subprocess.run(["sh",str(SCRIPT),arg],cwd=folder,
                env=dict(os.environ,PATH=work+":"+os.environ["PATH"],FAIL=fail),
                timeout=10,capture_output=True,text=True)
            self.assertEqual(json.loads(adapter.read_text()),initial)
            writes=folder/"writes"
            return result.returncode,writes.read_text().splitlines() if writes.exists() else []
    def test_unmodified(self):
        self.assertEqual(self.simulate("status"),(0,[]))
        self.assertEqual(self.simulate(Discoverable="boolean:true"),(0,[]))
        self.assertEqual(self.simulate(Powered="boolean:false"),(1,[]))
        self.assertEqual(self.simulate(fail="timeout"),(1,[]))
    def test_restore(self):
        self.assertEqual(self.simulate(),(0,["DiscoverableTimeout 60","Discoverable true",
                                            "Discoverable false","DiscoverableTimeout 0"]))
        rc,writes=self.simulate(fail="enable")
        self.assertNotEqual(rc,0)
        self.assertNotIn("Discoverable true",writes)

if __name__=="__main__":
    unittest.main()
