#!/usr/bin/env python3
# Unless explicitly stated otherwise all files in this repository are licensed
# under the MIT License.
# This product includes software developed at Guance Cloud (https://www.guance.com/).
# Copyright 2021-present Guance, Inc.

"""Check DataWay Secret modes and the Partner profile locally (Helm 3 and PyYAML)."""

import base64
from pathlib import Path
import re
import shutil
import subprocess
import tarfile
import tempfile

import yaml

ROOT = Path(__file__).resolve().parents[2]
PRESET = "values-gke-autopilot-partner.yaml"
SYNC = "gke-autopilot-partner-allowlist.yaml"
ALLOWLIST = yaml.safe_load(
    (ROOT / "docs/howtos/gke-autopilot/truewatch-datakit-autopilot-v2.yaml").read_text()
)


def helm(*args, error=None):
    result = subprocess.run(["helm", *map(str, args)], capture_output=True, text=True)
    if error is not None:
        assert result.returncode != 0, "Expected Helm to reject incompatible values"
        assert error in result.stderr, result.stderr
    elif result.returncode:
        raise RuntimeError(result.stderr)
    return result.stdout


def prepare(chart, version):
    # Render only the existing build templates in a temporary chart. Never run
    # make or overwrite the developer's generated chart metadata and values.
    params = {
        "Version": version,
        "HelmVersion": version.split("-")[0],
        "BrandDomain": "truewatch.com",
        "BrandChartRepo": "truewatch.com/chartrepo/truewatch",
        "DockerImageRepo": "pubrepo.truewatch.com/truewatch",
    }
    for source, target in [
        ("charts-Chart.template.yaml", "Chart.yaml"),
        ("charts-values.template.yaml", "values.yaml"),
        ("charts-values-gke-autopilot.template.yaml", "values-gke-autopilot.yaml"),
        ("charts-readme.template.md", "README.md"),
    ]:
        text = (ROOT / "templates" / source).read_text()
        for key, value in params.items():
            text = text.replace("{{." + key + "}}", value)
        assert "{{" not in text, f"Unhandled build template expression in {source}"
        (chart / target).write_text(text)


def render(chart, *args):
    text = helm("template", "datakit", chart, "--namespace", "datakit", "--no-hooks", *args)
    return [doc for doc in yaml.safe_load_all(text) if doc]


def resource(docs, kind):
    matches = [doc for doc in docs if doc["kind"] == kind]
    assert len(matches) == 1, f"Expected one {kind}, found {len(matches)}"
    return matches[0]


def check_partner(docs, version):
    assert {d["kind"] for d in docs} == {
        "ServiceAccount", "ClusterRole", "ClusterRoleBinding", "Secret", "Service", "DaemonSet"
    }, "YAML deployment must contain all resources and no hooks or synchronizer"
    ds = resource(docs, "DaemonSet")
    assert ds["metadata"]["labels"]["app.kubernetes.io/version"] == version
    pod = ds["spec"]["template"]
    assert pod["metadata"]["labels"]["cloud.google.com/matching-allowlist"] == ALLOWLIST["metadata"]["name"]
    spec = pod["spec"]
    assert all(spec[k] is False for k in ("hostNetwork", "hostPID", "hostIPC"))
    assert spec["dnsPolicy"] == "ClusterFirst"
    assert len(spec["containers"]) == 1 and not spec.get("initContainers")
    container = spec["containers"][0]
    approved = ALLOWLIST["matchingCriteria"]["containers"][0]
    assert container["name"] == approved["name"]
    assert container["image"] == approved["image"] + ":" + version
    for key, value in approved["securityContext"].items():
        assert container["securityContext"][key] == value
    assert container["securityContext"]["allowPrivilegeEscalation"] is False
    patterns = [entry["name"] for entry in approved["env"]]
    env = {entry["name"]: entry for entry in container["env"]}
    assert len(env) == len(container["env"]), "Duplicate environment variables"
    assert all(any(re.fullmatch(p, name) for p in patterns) for name in env)
    assert env["ENV_DATAWAY"]["valueFrom"]["secretKeyRef"] == {
        "name": "datakit-dataway", "key": "ENV_DATAWAY"
    }
    assert env["ENV_INPUT_CONTAINER_GCP_CLOUD_API_ENABLED"]["value"] == "false"
    assert env["ENV_INPUT_CONTAINER_ENABLE_K8S_NODE_LOCAL"]["value"] == "true"
    assert env["ENV_INPUT_CONTAINER_ENDPOINTS"]["value"] == "unix:///var/run/containerd/containerd.sock"
    assert env["HOST_ROOT"]["value"] == "/rootfs"
    mounts = {m["name"]: m for m in container["volumeMounts"]}
    assert set(mounts) == {m["name"] for m in approved["volumeMounts"]}
    for allowed in approved["volumeMounts"]:
        actual = mounts[allowed["name"]]
        assert all(actual[k] == v for k, v in allowed.items())
    volumes = {v["name"]: v for v in spec["volumes"]}
    approved_volumes = ALLOWLIST["matchingCriteria"]["volumes"]
    assert set(volumes) == {v["name"] for v in approved_volumes}
    for allowed in approved_volumes:
        actual = volumes[allowed["name"]]
        if "hostPath" in allowed:
            assert actual["hostPath"]["path"] == allowed["hostPath"]["path"]
            assert mounts[allowed["name"]]["readOnly"] is True
        else:
            assert actual == {"name": "cache", "emptyDir": {}}
    for rule in resource(docs, "ClusterRole")["rules"]:
        assert set(rule["verbs"]) <= {"get", "list", "watch"}
        assert not ({"pods/exec", "pods/log", "clusterroles"} & set(rule.get("resources", [])))
        assert "nonResourceURLs" not in rule
    assert resource(docs, "Secret")["metadata"]["name"] == "datakit-dataway"


def check_tolerations(chart, work):
    cases = [
        ("empty", []),
        ("single-field", [{"operator": "Exists"}]),
        ("multiple-fields", [
            {"key": "dedicated", "operator": "Equal", "value": "observability", "effect": "NoSchedule"},
        ]),
        ("no-execute", [
            {"key": "node.kubernetes.io/not-ready", "operator": "Exists",
             "effect": "NoExecute", "tolerationSeconds": 300},
        ]),
        ("multiple-entries", [
            {"key": "dedicated", "operator": "Exists", "effect": "NoSchedule"},
            {"key": "node.kubernetes.io/not-ready", "operator": "Exists",
             "effect": "NoExecute", "tolerationSeconds": 300},
        ]),
    ]
    for profile, kind, args in [
        ("regular", "DaemonSet", []),
        ("Cloud API", "Deployment", ["-f", chart / "values-gke-autopilot.yaml"]),
        ("Partner V2", "DaemonSet", ["-f", chart / PRESET]),
    ]:
        for name, tolerations in cases:
            values = work / f"tolerations-{name}.yaml"
            values.write_text(yaml.safe_dump({"tolerations": tolerations}))
            docs = render(chart, *args, "-f", values)
            pod_spec = resource(docs, kind)["spec"]["template"]["spec"]
            assert pod_spec.get("tolerations", []) == tolerations, (profile, name)


def check_scheduling(chart, work):
    selector = {"example.com/project": "project-a", "example.com/enabled": "true"}
    node_affinity = {
        "nodeAffinity": {
            "requiredDuringSchedulingIgnoredDuringExecution": {
                "nodeSelectorTerms": [
                    {"matchExpressions": [
                        {"key": "example.com/project", "operator": "In",
                         "values": ["project-a", "project-a-shared"]},
                        {"key": "example.com/excluded", "operator": "DoesNotExist"},
                    ]},
                    {"matchExpressions": [
                        {"key": "example.com/pool", "operator": "In", "values": ["dedicated"]},
                    ]},
                ],
            },
            "preferredDuringSchedulingIgnoredDuringExecution": [
                {"weight": 50, "preference": {"matchExpressions": [
                    {"key": "topology.kubernetes.io/zone", "operator": "In", "values": ["zone-a"]},
                ]}},
            ],
        },
    }
    pod_affinity = {
        "podAffinity": {
            "requiredDuringSchedulingIgnoredDuringExecution": [
                {"labelSelector": {"matchLabels": {"app": "project-a"}},
                 "namespaces": ["project-a"], "topologyKey": "kubernetes.io/hostname"},
            ],
        },
        "podAntiAffinity": {
            "preferredDuringSchedulingIgnoredDuringExecution": [
                {"weight": 100, "podAffinityTerm": {
                    "labelSelector": {"matchLabels": {"app": "other-agent"}},
                    "topologyKey": "kubernetes.io/hostname",
                }},
            ],
        },
    }
    cases = [
        ("omitted", {}),
        ("empty", {"nodeSelector": {}, "affinity": {}}),
        ("null", {"nodeSelector": None, "affinity": None}),
        ("selector", {"nodeSelector": selector}),
        ("node-affinity", {"affinity": node_affinity}),
        ("pod-affinity", {"affinity": pod_affinity}),
        ("combined", {"nodeSelector": selector, "affinity": {**node_affinity, **pod_affinity}}),
        ("tolerations", {"nodeSelector": selector, "affinity": node_affinity, "tolerations": [
            {"key": "dedicated", "operator": "Equal", "value": "project-a", "effect": "NoSchedule"},
        ]}),
    ]
    values = work / "scheduling.yaml"
    for profile, kind, args in [
        ("regular", "DaemonSet", []),
        ("deployment", "Deployment", ["--set", "workload.kind=Deployment"]),
        ("cloud", "Deployment", ["-f", chart / "values-gke-autopilot.yaml"]),
        ("partner", "DaemonSet", ["-f", chart / PRESET]),
    ]:
        baseline = resource(render(chart, *args), kind)["spec"]["template"]["spec"]
        assert "nodeSelector" not in baseline and "affinity" not in baseline, profile
        for name, settings in cases:
            values.write_text(yaml.safe_dump(settings))
            actual = resource(render(chart, *args, "-f", values), kind)["spec"]["template"]["spec"]
            for key in ("nodeSelector", "affinity"):
                if settings.get(key):
                    assert actual.pop(key) == settings[key], (profile, name, key)
                else:
                    assert key not in actual, (profile, name, key)
            if "tolerations" in settings:
                assert actual["tolerations"] == settings["tolerations"], (profile, name)
                actual["tolerations"] = baseline["tolerations"]
            assert actual == baseline, (profile, name, "unrelated Pod fields changed")
        helm("lint", chart, *args, "-f", values)


def check_extra_volumes(chart, work):
    extra = {
        "extraVolumes": [
            {"name": "internal-ca", "secret": {"secretName": "internal-ca", "defaultMode": 420}},
            {"name": "extra-config", "configMap": {"name": "extra-config"}},
        ],
        "extraVolumeMounts": [
            {"name": "internal-ca", "mountPath": "/etc/ssl/certs/internal-ca.crt",
             "subPath": "internal-ca.crt", "readOnly": True},
            {"name": "extra-config", "mountPath": "/etc/extra-config", "readOnly": True},
        ],
    }
    values = work / "extra-volumes.yaml"
    legacy = work / "existing-mounts.yaml"
    legacy.write_text(yaml.safe_dump({
        "iploc": {"enable": True},
        "git_repos": {"enable": True, "git_key_path": "test-key"},
        "dkconfig": [None, {}, {"name": "cpu.conf", "path": "/usr/local/datakit/conf.d/cpu.conf",
                      "value": "[[inputs.cpu]]"}],
    }))
    for profile, kind, args in [
        ("regular", "DaemonSet", []),
        ("deployment", "Deployment", ["--set", "workload.kind=Deployment"]),
        ("cloud", "Deployment", ["-f", chart / "values-gke-autopilot.yaml"]),
        ("partner", "DaemonSet", ["-f", chart / PRESET]),
    ]:
        baseline = resource(render(chart, *args), kind)["spec"]["template"]["spec"]
        for empty in ([], None):
            values.write_text(yaml.safe_dump({key: empty for key in extra}))
            actual = resource(render(chart, *args, "-f", values), kind)["spec"]["template"]["spec"]
            assert actual == baseline, (profile, empty)
        # Preserve all previously accepted ways of disabling dkconfig.
        for empty in (None, [], {}, False, 0, ""):
            values.write_text(yaml.safe_dump({"dkconfig": empty}))
            actual = resource(render(chart, *args, "-f", values), kind)["spec"]["template"]["spec"]
            assert actual == baseline, (profile, "dkconfig", empty)
        if profile == "partner":
            for key, entries in extra.items():
                values.write_text(yaml.safe_dump({key: entries}))
                helm("template", "datakit", chart, *args, "-f", values,
                     error="GKE Autopilot Partner v2 does not support extraVolumes or extraVolumeMounts")
            continue
        # Extra mounts must coexist with the optional mounts and leave init containers unchanged.
        args = [*args, "-f", legacy]
        baseline = resource(render(chart, *args), kind)["spec"]["template"]["spec"]
        for additions in ({"extraVolumes": extra["extraVolumes"]}, extra,
                          {"extraVolumeMounts": [{"name": "cache", "mountPath": "/custom/cache"}]}):
            values.write_text(yaml.safe_dump(additions))
            docs = render(chart, *args, "-f", values)
            actual = resource(docs, kind)["spec"]["template"]["spec"]
            assert actual["volumes"] == baseline["volumes"] + additions.get("extraVolumes", [])
            mounts = additions.get("extraVolumeMounts", [])
            assert actual["containers"][0]["volumeMounts"] == \
                baseline["containers"][0]["volumeMounts"] + mounts
            assert not any(doc["kind"] == "Secret" for doc in docs)
            actual["volumes"] = baseline["volumes"]
            actual["containers"][0]["volumeMounts"] = baseline["containers"][0]["volumeMounts"]
            assert actual == baseline, profile
        helm("lint", chart, *args, "-f", values)


def check_extra_volume_conflicts(chart, work):
    values = work / "volume-conflicts.yaml"
    optional = {
        "iploc": {"enable": True},
        "git_repos": {"enable": True, "git_key_path": "test-key"},
        "dkconfig": [{"name": "cpu.conf", "path": "/custom/cpu.conf", "value": "[[inputs.cpu]]"}],
    }
    for kind, args in [
        ("DaemonSet", []),
        ("Deployment", ["--set", "workload.kind=Deployment"]),
        ("Deployment", ["-f", chart / "values-gke-autopilot.yaml"]),
    ]:
        for settings in ({}, optional):
            values.write_text(yaml.safe_dump(settings))
            pod = resource(render(chart, *args, "-f", values), kind)["spec"]["template"]["spec"]
            for option, key, entries in [
                ("extraVolumes", "name", pod["volumes"]),
                ("extraVolumeMounts", "mountPath", pod["containers"][0]["volumeMounts"]),
            ]:
                for entry in entries:
                    values.write_text(yaml.safe_dump({**settings, option: [entry]}))
                    helm("template", "datakit", chart, *args, "-f", values,
                         error=f'{option}[0].{key} "{entry[key]}" conflicts with an existing entry')
                # An otherwise valid entry must also be rejected when repeated in the extra list.
                entry = ({"name": "custom", "emptyDir": {}} if option == "extraVolumes" else
                         {"name": "cache", "mountPath": "/custom/cache"})
                values.write_text(yaml.safe_dump({**settings, option: [entry, entry]}))
                helm("template", "datakit", chart, *args, "-f", values,
                     error=f'{option}[1].{key} "{entry[key]}" conflicts with an existing entry')

        # Disabled optional volumes do not reserve names or paths. A single volume may
        # be mounted at several paths, and nested mount paths are valid Kubernetes input.
        additions = {
            "extraVolumes": [{"name": name, "emptyDir": {}}
                             for name in ("datakit-ipdb", "id-rsa", "datakit-conf")],
            "extraVolumeMounts": [
                {"name": "datakit-ipdb", "mountPath": "/usr/local/datakit/data/ipdb/iploc/"},
                {"name": "id-rsa", "mountPath": "/usr/local/datakit/id_rsa"},
                {"name": "datakit-conf", "mountPath": "/custom/cpu.conf"},
                {"name": "cache", "mountPath": "/custom/cache"},
                {"name": "cache", "mountPath": "/custom/cache/nested"},
                {"name": "cache", "mountPath": "/host-cache"},
            ],
            "datakit": {"cache": {"mountPath": "/host-cache"}},
        }
        values.write_text(yaml.safe_dump(additions))
        pod = resource(render(chart, *args, "-f", values), kind)["spec"]["template"]["spec"]
        assert pod["volumes"][-3:] == additions["extraVolumes"]
        assert pod["containers"][0]["volumeMounts"][-6:] == additions["extraVolumeMounts"]
        helm("lint", chart, *args, "-f", values)
    # Cloud API mode does not render the host mounts from the regular mode.
    values.write_text(yaml.safe_dump({
        "extraVolumes": [{"name": "rootfs", "emptyDir": {}}],
        "extraVolumeMounts": [{"name": "rootfs", "mountPath": "/rootfs"}],
    }))
    render(chart, "-f", chart / "values-gke-autopilot.yaml", "-f", values)


def check_external_dataway_secret(chart):
    for kind, args in [
        ("DaemonSet", []),
        ("Deployment", ["--set", "workload.kind=Deployment"]),
        ("Deployment", ["-f", chart / "values-gke-autopilot.yaml"]),
        ("DaemonSet", ["-f", chart / PRESET]),
    ]:
        docs = render(chart, *args,
                      "--set", "datakit.dataway_secret_enabled=true",
                      "--set", "datakit.dataway_secret_create=false",
                      "--set-string", "datakit.dataway_url=",
                      "--set", "datakit.dataway_secret_name=external-dataway",
                      "--set", "datakit.dataway_secret_key=url")
        assert not any(doc["kind"] == "Secret" for doc in docs), "External Secret must not be rendered"
        env = resource(docs, kind)["spec"]["template"]["spec"]["containers"][0]["env"]
        dataway = [entry for entry in env if entry["name"] == "ENV_DATAWAY"]
        assert len(dataway) == 1, "Expected a single ENV_DATAWAY"
        assert "value" not in dataway[0], "External Secret must not fall back to a literal URL"
        ref = dataway[0]["valueFrom"]["secretKeyRef"]
        assert ref["name"] == "external-dataway" and ref["key"] == "url"
        assert ref.get("optional", False) is False, "Missing Secret or key must prevent startup"
        # Even a populated URL must be unused in external mode.
        unused_url = "https://example.invalid/unused-dataway"
        docs = render(chart, *args,
                      "--set", "datakit.dataway_secret_enabled=true",
                      "--set", "datakit.dataway_secret_create=false",
                      "--set-string", f"datakit.dataway_url={unused_url}")
        output = yaml.safe_dump_all(docs)
        assert unused_url not in output
        assert base64.b64encode(unused_url.encode()).decode() not in output
        assert not any(doc["kind"] == "Secret" for doc in docs)


def check_dataway_secret_compatibility(chart):
    url = "https://example.invalid/chart-managed-dataway"
    for kind in ("DaemonSet", "Deployment"):
        # null removes the new default, exercising values from older releases.
        for enabled, create in [
            (False, None), (False, True), (False, False), (False, "null"),
            (True, None), (True, True), (True, "null"),
        ]:
            args = ["--set", f"workload.kind={kind}",
                    "--set", f"datakit.dataway_secret_enabled={str(enabled).lower()}",
                    "--set-string", f"datakit.dataway_url={url}",
                    "--set", "datakit.dataway_secret_name=managed-dataway",
                    "--set", "datakit.dataway_secret_key=url"]
            if create is not None:
                args += ["--set", f"datakit.dataway_secret_create={str(create).lower()}"]
            docs = render(chart, *args)
            env = resource(docs, kind)["spec"]["template"]["spec"]["containers"][0]["env"]
            dataway = [entry for entry in env if entry["name"] == "ENV_DATAWAY"]
            assert len(dataway) == 1
            if enabled:
                secret = resource(docs, "Secret")
                assert secret["metadata"]["name"] == "managed-dataway"
                assert secret["metadata"]["namespace"] == "datakit"
                assert base64.b64decode(secret["data"]["url"]).decode() == url
                assert dataway[0]["valueFrom"]["secretKeyRef"] == {"name": "managed-dataway", "key": "url"}
            else:
                assert not any(doc["kind"] == "Secret" for doc in docs)
                assert dataway == [{"name": "ENV_DATAWAY", "value": url}]


def check_dataway_secret_validation(chart, work):
    for kind in ("DaemonSet", "Deployment"):
        for create in ("true", "false"):
            for field in ("dataway_secret_name", "dataway_secret_key"):
                helm("template", "datakit", chart,
                     "--set", f"workload.kind={kind}",
                     "--set", "datakit.dataway_secret_enabled=true",
                     "--set", f"datakit.dataway_secret_create={create}",
                     "--set-string", f"datakit.{field}=",
                     error=f"datakit.{field} is required")
        for entry in [
            {"name": "ENV_DATAWAY", "value": "https://example.invalid/duplicate"},
            {"name": "ENV_DATAWAY", "valueFrom": {"secretKeyRef": {"name": "other", "key": "url"}}},
        ]:
            values = work / "duplicate-dataway.yaml"
            values.write_text(yaml.safe_dump({"extraEnvs": [entry]}))
            helm("template", "datakit", chart, "-f", values,
                 "--set", f"workload.kind={kind}",
                 "--set", "datakit.dataway_secret_enabled=true",
                 "--set", "datakit.dataway_secret_create=false",
                 error="extraEnvs must not define ENV_DATAWAY when using an external DataWay Secret")


def main():
    version = yaml.safe_load((ROOT / "gitlab-ci.yml").read_text())["variables"]["CI_VERSION"]
    with tempfile.TemporaryDirectory(prefix="datakit-partner-chart-") as work:
        work = Path(work)
        chart = work / "datakit"
        shutil.copytree(ROOT / "charts/datakit", chart)
        prepare(chart, version)
        preset = ["-f", chart / PRESET]
        helm("lint", chart)
        helm("lint", chart, *preset)
        check_tolerations(chart, work)
        check_scheduling(chart, work)
        check_extra_volumes(chart, work)
        check_extra_volume_conflicts(chart, work)
        check_external_dataway_secret(chart)
        check_dataway_secret_compatibility(chart)
        check_dataway_secret_validation(chart, work)
        regular = resource(render(chart), "DaemonSet")["spec"]["template"]["spec"]
        assert regular["hostNetwork"] is True
        assert regular["containers"][0]["securityContext"]["privileged"] is True
        cloud_args = ["-f", chart / "values-gke-autopilot.yaml"]
        helm("lint", chart, *cloud_args)
        cloud = resource(render(chart, *cloud_args), "Deployment")["spec"]["template"]["spec"]
        assert all(cloud[k] is False for k in ("hostNetwork", "hostPID", "hostIPC"))
        assert cloud["volumes"] == [{"emptyDir": {}, "name": "cache"}]
        cloud_env = {e["name"]: e for e in cloud["containers"][0]["env"]}
        assert cloud_env["ENV_INPUT_CONTAINER_GCP_CLOUD_API_ENABLED"]["value"] == "true"
        docs = render(chart, *preset)
        check_partner(docs, version)
        assert docs == render(chart, *preset), "Unchanged Partner config should render deterministically"
        annotations = resource(docs, "DaemonSet")["spec"]["template"]["metadata"]["annotations"]
        changed = render(chart, *preset, "--set", "datakit.dataway_url=https://example.invalid/changed")
        new_annotations = resource(changed, "DaemonSet")["spec"]["template"]["metadata"]["annotations"]
        assert annotations["checksum/secret"] != new_annotations["checksum/secret"], "DataWay changes must restart Pods"
        values = work / "user-values.yaml"
        extra_envs = [
            {"name": "ENV_INPUT_DK_INTERVAL", "value": "30s"},
            {"name": "ENV_NAMESPACE", "valueFrom": {"configMapKeyRef": {"name": "settings", "key": "namespace"}}},
            {"name": "ENV_HTTP_PUBLIC_APIS", "valueFrom": {"secretKeyRef": {"name": "settings", "key": "apis"}}},
        ]
        values.write_text(yaml.safe_dump({"extraEnvs": extra_envs}))
        configured = render(chart, *preset, "-f", values)
        check_partner(configured, version)
        env = resource(configured, "DaemonSet")["spec"]["template"]["spec"]["containers"][0]["env"]
        assert all(e in env for e in extra_envs)
        for setting, error in [
            ("gkeAutopilot.enabled=true", "mutually exclusive"),
            ("workload.kind=Deployment", "requires workload.kind=DaemonSet"),
            ("gkeAutopilotPartner.allowlistName=", "requires gkeAutopilotPartner.allowlistName"),
            ("iploc.enable=true", "does not support"),
            ("git_repos.enable=true,git_repos.git_key_path=key", "does not support"),
            ("extraEnvs[0].name=HOST_ETC,extraEnvs[0].value=/etc", "names must match"),
        ]:
            helm("template", "datakit", chart, *preset, "--set", setting, error=error)
        # A subsequent release must select its new image without updating the preset.
        prepare(chart, "9.99.0")
        check_partner(render(chart, *preset), "9.99.0")
        prepare(chart, version)
        helm("package", chart, "--destination", work)
        package = work / f"datakit-{version.split('-')[0]}.tgz"
        unpacked = work / "unpacked"
        with tarfile.open(package) as archive:
            assert f"datakit/{PRESET}" in archive.getnames()
            assert f"datakit/{SYNC}" in archive.getnames()
            archive.extractall(unpacked, filter="data")
        packaged_chart = unpacked / "datakit"
        sync = yaml.safe_load((packaged_chart / SYNC).read_text())
        assert sync["kind"] == "AllowlistSynchronizer"
        assert sync["spec"]["allowlistPaths"] == [
            "TrueWatch/datakit/" + ALLOWLIST["metadata"]["name"] + ".yaml"
        ]
        packaged_docs = render(packaged_chart, "-f", packaged_chart / PRESET)
        assert packaged_docs == docs, "Customer YAML rendered from the package must match local output"
        check_partner(packaged_docs, version)
        check_external_dataway_secret(packaged_chart)
        check_scheduling(packaged_chart, work)
        # A Chart-only release must continue to use the existing DataKit image.
        helm("package", chart, "--version", "2.14.1", "--app-version", "2.14.0", "--destination", work)
        docs = render(work / "datakit-2.14.1.tgz",
                      "--set", "datakit.dataway_secret_enabled=true",
                      "--set", "datakit.dataway_secret_create=false",
                      "--set-string", "datakit.dataway_url=")
        assert not any(doc["kind"] == "Secret" for doc in docs)
        workload = resource(docs, "DaemonSet")
        assert workload["metadata"]["labels"]["helm.sh/chart"] == "datakit-2.14.1"
        assert workload["spec"]["template"]["spec"]["containers"][0]["image"] == \
            "pubrepo.truewatch.com/truewatch/datakit:2.14.0"
    print(f"PASS: chart lint, regular/Cloud API modes, Partner V2, CI_VERSION={version}, "
          "tolerations (15 cases), scheduling (32 cases each for source and packaged charts), "
          "extra volumes and mounts (including conflicts), next release image, ENV references, Secret rollout, "
          "external/managed/literal DataWay modes, invalid settings, package and YAML, Chart-only release")


if __name__ == "__main__":
    main()
