#!/usr/bin/env python3
"""Run native SNMP batch checks on three owned DKs in a live test workspace."""
import argparse
import json
from pathlib import Path
import time
import simulate
from simulate import Scenario, request
from verify_batch_profiles import ProfileChecks

class LiveScenario(Scenario):
    def __init__(self, environment):
        self.root = Path(environment["root"])
        assert self.root.parent == Path("/tmp") and self.root.name.startswith("dca-openapi-e2e-")
        self.base = environment["url"]
        assert self.base.startswith(("http://localhost:","http://127.0.0.1:"))
        self.token = Path(environment["token_file"]).read_text()
        simulate.WORKSPACE = environment["workspace"]
        self.steps, self.tasks = [], []
        status, value = self.api("/hosts")
        assert status == 200 and len(value["content"]) == 3
        self.nodes = {}
        for index, host in enumerate(sorted(value["content"],key=lambda row:row["host_name"])):
            name = host["host_name"]
            assert name.startswith("dca-e2e-node-") and name in environment["nodes"]
            metadata = environment["nodes"][name]
            root = Path(metadata["root"])
            assert root.parent == self.root
            self.nodes["node-"+str(index+1)] = {"name":name,"root":root,"url":metadata["url"],"host_id":host["host_id"]}
    def api(self,path,method="GET",data=None,key=None,idem=None):
        return request(self.base+"/openapi/v1"+path,method,data,self.token,idem)

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--environment",type=Path,required=True)
    args = parser.parse_args()
    environment = json.loads(args.environment.read_text())
    scenario = LiveScenario(environment)
    for node in scenario.nodes.values():
        assert not (node["root"] / "agent/conf.d/snmp/batch-profile-e2e.conf").exists()
        for file in ["batch-router.yaml","_batch-template.yaml","batch-dependent.yaml"]:
            assert not (node["root"] / "agent/conf.d/snmp/extra_profiles" / file).exists()
    started = time.time()
    ProfileChecks(scenario).run()
    for node in scenario.nodes.values():
        (node["root"] / "agent/conf.d/snmp/batch-profile-e2e.conf").unlink()
    _,results,_ = scenario.submit({"operation":"reload","targets":[{"host_id":n["host_id"]} for n in scenario.nodes.values()]})
    assert all(row["state"]=="succeeded" for row in results.values())
    scenario.record("temporary SNMP collector configurations removed and all three DKs reloaded")
    report = {"passed":True,"workspace":environment["workspace"],"dataway":environment["dataway"],"nodes":3,"steps":scenario.steps,"task_ids":scenario.tasks,"elapsed_seconds":round(time.time()-started,1),"not_covered":["physical SNMP devices"],"root":str(scenario.root)}
    target = scenario.root / "live-profile-report.json"
    target.write_text(json.dumps(report,indent=2,ensure_ascii=False))
    print("Report: "+str(target),flush=True)

if __name__ == "__main__":
    main()
