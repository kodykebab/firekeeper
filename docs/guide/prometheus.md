# Read the metrics with Prometheus

The web UI and `fk top` show the metrics of Firekeeper. If you already use Prometheus and Grafana, Prometheus can read the same values from the controller.

## Connect

You need `fk` on a computer with the role `admin`. Prometheus must reach the address of the controller, which is only open in your private network.

1. Give Prometheus its own key:

   ```sh
   fk prometheus ./firekeeper-prometheus
   ```

   The command writes `client.key`, `client.crt` and `controller.crt` into the directory. Then it prints the lines for Prometheus.

2. Copy the directory to the host of Prometheus. The user that runs Prometheus must be able to read `client.key`, and nobody else should. In the official container image, this is the user 65534:

   ```sh
   sudo chown -R 65534 firekeeper-prometheus
   ```

3. Add the printed lines to `prometheus.yml`. Change the three paths if the files are in another place, for example in a container:

   ```yaml
   scrape_configs:
     - job_name: firekeeper
       scheme: https
       static_configs:
         - targets: ["192.168.1.10:7443"]
       tls_config:
         server_name: controller.firekeeper
         ca_file: /etc/prometheus/firekeeper/controller.crt
         cert_file: /etc/prometheus/firekeeper/client.crt
         key_file: /etc/prometheus/firekeeper/client.key
   ```

4. Load the configuration again. The page Targets of Prometheus shows `firekeeper` as up.

If the command stops before its end, run it again with the same directory. For a second Prometheus, use another directory and add `--name`.

## Metrics

| Metric | Meaning |
| --- | --- |
| `firekeeper_node_state` | 1 for the current `state` of a node: `online`, `sleeping`, `stale`, `unreachable`, `recovering` or `unknown` |
| `firekeeper_workload_state` | 1 for the current `state` of a workload, as in `fk ps`: for example `running`, `asleep`, `blocked`, `unhealthy` or `failed` |
| `firekeeper_node_...` | CPU, memory, swap, disks, network, pressure, GPU and battery of a node |
| `firekeeper_workload_...` | CPU, memory, disk, network and pressure of a container or VM, also of those that you only observe |

The end of a name is the unit, such as `_bytes`, `_percent` or `_bytes_per_second`. The labels are `node`, `workload`, `id` and `device`. Speeds are already an average over ten seconds, so do not use `rate()` with them.

The agents measure every ten seconds. A value that is missing now, for example of a host that sleeps, is absent. It is never zero and never an old value.

Two rules for alerts as an example:

```yaml
- alert: AppHasAProblem
  expr: firekeeper_workload_state{state=~"blocked|unhealthy|failed"} == 1
  for: 5m
- alert: DiskIsNearlyFull
  expr: firekeeper_node_disk_free_bytes / firekeeper_node_disk_total_bytes < 0.1
  for: 30m
```

Firekeeper can also [send messages](messages.md) without Prometheus.

## Rights

Prometheus is a [device](security.md#roles) with the role `viewer` for the whole cluster. It can see state, events and metrics, and it can change nothing. `fk device list` shows it, and `fk device revoke` ends its access at once.
