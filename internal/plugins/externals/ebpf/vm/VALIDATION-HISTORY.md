# Historical eBPF validation evidence

The current results and acceptance boundaries are in [MEMORY-VALIDATION.md](MEMORY-VALIDATION.md).
This cleanup replaces the accumulating experiment reports with that current
summary. It does not change their verdicts or turn failed runs into passes.

All original reports, commands, source and binary hashes, failed samples and
limitations remain in commit `2428eafad1f93597398b25e7ecb496e26b054e50`. The pinned links below are independent
of branch movement. A local byte-for-byte archive and SHA-256 manifest also exist
at `/home/vico/labs/dk-ebpf-cleanup-20261020/original-validation` and
`/home/vico/labs/dk-ebpf-cleanup-20261020/validation-archive-manifest.json`;
these local paths are supplementary and are not needed to read the Git history.

The [complete chronological report](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/MEMORY-VALIDATION.md)
retains intermediate i386 shutdown failures, old strict-L7 failures, rejected
testing candidates and measurements that did not demonstrate lower RSS.
The two most recent reports remain in this directory:
[state/storage](state-storage-validation-20261020.json) and
[recovery scheduling](recovery-scheduling-validation-20261020.json).

To recover any historical file from a checkout:

```sh
git show 2428eafad1f93597398b25e7ecb496e26b054e50:internal/plugins/externals/ebpf/vm/FILE.json > /tmp/FILE.json
```

| Historical report | Original SHA-256 |
| --- | --- |
| [capture-contention-validation-20261015.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/capture-contention-validation-20261015.json) | `8e4a5fee35589efdfd44741bf35fefaa4222721d4c7c0767a5b270e08203c47e` |
| [continuous-http-nat-validation-20261019.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/continuous-http-nat-validation-20261019.json) | `92a4d1445c2261b836a5addaff06f9b4446e43b7819706222e0c1dff5658a84d` |
| [cpu-validation-20261015.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/cpu-validation-20261015.json) | `6eabc10b5e98391fa9202e3b6481d1c04519f8c9125cf3febfda513c207b5ad9` |
| [default-gather-validation-20261018.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/default-gather-validation-20261018.json) | `e3ffb9d54b762628e80a736efd166d6e6a7b585825f723f5b250768c4a110c99` |
| [dns-retirement-validation-20261015.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/dns-retirement-validation-20261015.json) | `cf0e2a679b02a7adfd0935d70466133c3f4648b2d856961b3de9dea199dbb534` |
| [file-read-validation-20261019.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/file-read-validation-20261019.json) | `32f606148be0e0b868110fc03bac82e8a3f64020d058f06aae16723a497c9c27` |
| [ipvs-validation-20261016.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/ipvs-validation-20261016.json) | `d01d3ba513f00332b32286d424faaacc6b4138881d60a2ebc87173be25acab24` |
| [l7-retention-validation-20261018.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/l7-retention-validation-20261018.json) | `74ebc08f9dee406443f480be163cfcdf18d7ab3fcbe3aba80796dc997f3da535` |
| [memory-backpressure-20261015.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/memory-backpressure-20261015.json) | `debec634c6cd98f3e5c024b20c90a33751d4e218d70fa6dbd7d89c9088c272d0` |
| [memory-progress-20261016.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/memory-progress-20261016.json) | `dd6608bb665ea336c1c2e26e089798e77059c841059d34a3e73b4903da4f059e` |
| [memory-validation-20261015.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/memory-validation-20261015.json) | `29394ea1b8c2463c31b5601d826c0c4319fee62313751c81d9d7183dc9fadce2` |
| [nat-validation-20261016.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/nat-validation-20261016.json) | `d8dc29d84cfc4e7d17a9cf73cda276127d19520fb80e071833163bd73e84208b` |
| [netflow-algorithm-validation-20261019.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/netflow-algorithm-validation-20261019.json) | `b2ddfbd9244f38847e6a75af3755f7384f1e0467916ac0af0627d6e06a835b47` |
| [overall-validation-20261017.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/overall-validation-20261017.json) | `a604a732ace5dfe01acfc2310ae2cf9500686f7db9ffedde9693fc35e730db52` |
| [overflow-validation-20261020.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/overflow-validation-20261020.json) | `1975c7b9bcf4412b8eeb34537da06448d537efd3d83da9e538395c2f40e2f638` |
| [payload-drain-validation-20261018.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/payload-drain-validation-20261018.json) | `10020c6a0bf8218c27ac52253e2494374ddc02cd9063d47d8d6db35d64258f1b` |
| [plugin-review-validation-20261018.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/plugin-review-validation-20261018.json) | `2010f9937f51398bec894a9655eeb05917495dfd6dd0e71f32b3d333bbfda48b` |
| [probe-overhead-validation-20261019.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/probe-overhead-validation-20261019.json) | `f44cca4e6c82bd1283fdab244e2eb681544d7f112a72c8c62c7e12337a70c202` |
| [recovery-deadline-validation-20261020.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/recovery-deadline-validation-20261020.json) | `f2c32d70281a935c49db77cd596928928ce7ca6d4e1c49512621b21e164d78c4` |
| [resource-retest-20261019.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/resource-retest-20261019.json) | `888a91c67ae5cfe78a985d391025b64e5cf36a239b291fc99cb92e71ffd9ecf6` |
| [resource-validation-20261019.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/resource-validation-20261019.json) | `f778453153d2c5ec8334f4087ea70822d81d0ea0220cfc0863f5e435d7d5150e` |
| [retransmit-validation-20261019.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/retransmit-validation-20261019.json) | `59f8a63d7f311b604b7db194cd5fe0a3bbdf8f317c5a041ac6d9376972ab6e3d` |
| [review-3279-validation-20261019.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/review-3279-validation-20261019.json) | `c9e2ada51e54a291465fecea3e8f5f0e2dc9916f03286720ec3238f15f1b054d` |
| [review-3280-validation-20261019.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/review-3280-validation-20261019.json) | `ed4b0dd9b3938f5b0484680587512247407d159b736014b34decdd576176b090` |
| [review-3281-validation-20261019.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/review-3281-validation-20261019.json) | `fad934a6d50a01c6bb00c5c125d4c4f688a2974b91065786ea49fe59d8a2ce1f` |
| [review-3282-validation-20261019.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/review-3282-validation-20261019.json) | `c6b5cd39b6ca692ff67cf257746975d8f1e656e7336989fd3b66dd182b85f98a` |
| [review-fixes-validation-20261019.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/review-fixes-validation-20261019.json) | `5ad1cdc8a3ef36fd0cbfb04173bc997091db7b4fb15d8e13eb719e38a34fdc87` |
| [throughput-validation-20261019.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/throughput-validation-20261019.json) | `ac54c4896c3226d33ea657688272383b3f4b5475730be1b9c914f6b00b4f1e20` |
| [transaction-native-validation-20261018.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/transaction-native-validation-20261018.json) | `cac0d17448e7c37058f5716da471ef2b757ed12b779700e29d895ab5ea808828` |
| [transaction-state-validation-20261018.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/transaction-state-validation-20261018.json) | `8ffe6e70efd7f8c47382ad7870690d8f984b8d6281c291d64a61c897539f90db` |
