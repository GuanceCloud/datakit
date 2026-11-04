#!/usr/bin/env python3
"""Private URL QA: local SSO fixture, three real DKs and an old-metadata simulator."""
import argparse
import json
from pathlib import Path
import signal
import threading
from urllib.parse import urlsplit
import simulate

class PrivateFixture(simulate.Fixture):
    def handle_request(self):
        path = urlsplit(self.path).path
        if path == "/__login":
            self.send_response(302)
            self.send_header("Location", self.scenario.base + "/sso/login?code=manager")
            self.end_headers()
            return
        if path.startswith("/__docs/"):
            body = ("<!doctype html><meta charset=utf-8><title>Private documentation fixture</title>"
                    "<h1>Private documentation fixture</h1><p>Custom DCA_DOC_URL reached successfully.</p><p>" + path + "</p>").encode()
            self.send_response(200)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        super().handle_request()

class PrivateScenario(simulate.Scenario):
    def spawn(self, args, log):
        if args[1] == "dca":
            fixture = args[args.index("-fixture") + 1]
            self.env["DCA_LOGIN_URL"] = fixture + "/__login"
            self.env["DCA_DOC_URL"] = fixture + "/__docs/observability"
            args += ["-console-web", "http://console-web.namespace.svc"]
        return super().spawn(args, log)

def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary",required=True)
    parser.add_argument("--web",required=True)
    parser.add_argument("--port",type=int,required=True)
    parser.add_argument("--include-legacy", action="store_true", help="include the limited old-metadata simulator for inventory tests only")
    args=parser.parse_args()
    simulate.Fixture=PrivateFixture
    s=PrivateScenario(args.binary)
    stop=threading.Event()
    for sig in (signal.SIGTERM,signal.SIGINT):
        signal.signal(sig,lambda *_:stop.set())
    try:
        s.start(args.web,args.port)
        task,targets,_=s.submit(s.payload("create",apply="reload"))
        assert all(t["state"] == "succeeded" for t in targets.values()),targets
        if args.include_legacy:
            s.spawn(["-component","legacy-agent","-root",str(s.root/"legacy"),"-dca",s.base.replace("http:","ws:")+"/ws","-node","legacy-protocol-demo"],s.root/"legacy-process.log")
        print("READY " + json.dumps({"url":s.base,"root":str(s.root),"private_login":s.env["DCA_LOGIN_URL"],"private_docs":s.env["DCA_DOC_URL"],"native_dk_count":3,"legacy_metadata_simulators":int(args.include_legacy)}),flush=True)
        stop.wait(3600)
    finally:
        s.close()

if __name__ == "__main__":
    main()
