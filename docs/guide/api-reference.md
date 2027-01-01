# Read API reference

Generated from the protobuf schemas. See [authentication and examples](api.md) before making a call. All methods are unary Connect requests over HTTP/2.

| Procedure | Request | Response |
| --- | --- | --- |
| `/firekeeper.v1.IdentityService/WhoAmI` | [WhoAmIRequest](#whoamirequest) | [WhoAmIResponse](#whoamiresponse) |
| `/firekeeper.v1.NodeService/List` | [NodeServiceListRequest](#nodeservicelistrequest) | [NodeServiceListResponse](#nodeservicelistresponse) |
| `/firekeeper.v1.StackService/List` | [StackServiceListRequest](#stackservicelistrequest) | [StackServiceListResponse](#stackservicelistresponse) |
| `/firekeeper.v1.WorkloadService/List` | [WorkloadServiceListRequest](#workloadservicelistrequest) | [WorkloadServiceListResponse](#workloadservicelistresponse) |
| `/firekeeper.v1.DeployService/List` | [DeployServiceListRequest](#deployservicelistrequest) | [DeployServiceListResponse](#deployservicelistresponse) |
| `/firekeeper.v1.DiscoveryService/List` | [DiscoveryServiceListRequest](#discoveryservicelistrequest) | [DiscoveryServiceListResponse](#discoveryservicelistresponse) |

## BuildLimits

| Field | Type |
| --- | --- |
| `time` | google.protobuf.Duration |
| `memory_bytes` | int64 |

## CallStatus

| Field | Type |
| --- | --- |
| `path` | string |
| `schedule` | string |
| `next_at` | google.protobuf.Timestamp |
| `missed_at` | google.protobuf.Timestamp |
| `last` | [TaskRun](#taskrun) |

## Commit

| Field | Type |
| --- | --- |
| `repository` | string |
| `branch` | string |
| `directory` | string |
| `id` | string |
| `tried_at` | google.protobuf.Timestamp |
| `building` | bool |
| `problem` | string |
| `retry_at` | google.protobuf.Timestamp |
| `pull_request` | int32 |
| `waiting_for` | string |
| `wait_until` | google.protobuf.Timestamp |

## Connectivity

- `CONNECTIVITY_UNSPECIFIED` (0)
- `CONNECTIVITY_UNKNOWN` (1)
- `CONNECTIVITY_RECOVERING` (2)
- `CONNECTIVITY_ONLINE` (3)
- `CONNECTIVITY_STALE` (4)
- `CONNECTIVITY_UNREACHABLE` (5)
- `CONNECTIVITY_SLEEPING` (6)

## Conversion

| Field | Type |
| --- | --- |
| `state` | [ConversionState](#conversionstate) |
| `error` | string |
| `changed_at` | google.protobuf.Timestamp |
| `old_containers` | repeated string |
| `can_undo` | bool |

## ConversionState

- `CONVERSION_STATE_UNSPECIFIED` (0)
- `CONVERSION_STATE_BACKING_UP` (1)
- `CONVERSION_STATE_STOPPING` (2)
- `CONVERSION_STATE_STARTING` (3)
- `CONVERSION_STATE_RETURNING` (4)
- `CONVERSION_STATE_SUCCEEDED` (5)
- `CONVERSION_STATE_FAILED` (6)
- `CONVERSION_STATE_UNDONE` (7)

## Deploy

| Field | Type |
| --- | --- |
| `image` | string |
| `at` | google.protobuf.Timestamp |
| `actor` | string |
| `current` | bool |
| `id` | string |
| `state` | [DeployState](#deploystate) |
| `workload_id` | string |
| `stack` | string |
| `workload` | string |
| `node` | string |
| `ended_at` | google.protobuf.Timestamp |
| `problem` | string |
| `can_roll_back` | bool |
| `commit` | [DeployedCommit](#deployedcommit) |
| `before_deploy` | string |

## DeployServiceListRequest

| Field | Type |
| --- | --- |
| `workload_id` | string |

## DeployServiceListResponse

| Field | Type |
| --- | --- |
| `deploys` | repeated [Deploy](#deploy) |
| `commit` | [Commit](#commit) |
| `switch_warning` | string |
| `pull_tests` | repeated [Deploy](#deploy) |
| `pull_requests_problem` | string |

## DeployState

- `DEPLOY_STATE_UNSPECIFIED` (0)
- `DEPLOY_STATE_RUNNING` (1)
- `DEPLOY_STATE_SUCCEEDED` (2)
- `DEPLOY_STATE_FAILED` (3)
- `DEPLOY_STATE_STOPPED` (4)
- `DEPLOY_STATE_INTERRUPTED` (5)

## DeployedCommit

| Field | Type |
| --- | --- |
| `repository` | string |
| `pull_request` | int32 |
| `id` | string |
| `title` | string |
| `author` | string |

## DesiredState

- `DESIRED_STATE_UNSPECIFIED` (0)
- `DESIRED_STATE_RUNNING` (1)
- `DESIRED_STATE_STOPPED` (2)
- `DESIRED_STATE_REMOVED` (3)

## Device

| Field | Type |
| --- | --- |
| `id` | string |
| `name` | string |
| `approved` | bool |
| `fingerprint` | string |
| `created_at` | google.protobuf.Timestamp |
| `grants` | repeated [GrantEntry](#grantentry) |

## Discovered

| Field | Type |
| --- | --- |
| `id` | string |
| `node` | string |
| `kind` | [WorkloadKind](#workloadkind) |
| `name` | string |
| `state` | [ObservedState](#observedstate) |
| `image` | string |
| `compose_project` | string |
| `vagrant_directory` | string |
| `ports` | repeated string |
| `mounts` | repeated string |
| `networks` | repeated string |
| `restart_policy` | string |
| `environment_names` | repeated string |
| `observed` | bool |
| `runtime` | string |
| `fresh` | bool |
| `memory_limit_bytes` | int64 |
| `raw_state` | string |
| `started_at` | google.protobuf.Timestamp |
| `age` | google.protobuf.Duration |
| `runtime_id` | string |
| `takeover_problem` | string |
| `compose_service` | string |
| `depends_on` | repeated string |
| `can_administer` | bool |
| `project_problem` | string |
| `takeover_version` | string |
| `project_version` | string |

## DiscoveryServiceListRequest

| Field | Type |
| --- | --- |
| `node` | string |

## DiscoveryServiceListResponse

| Field | Type |
| --- | --- |
| `workloads` | repeated [Discovered](#discovered) |
| `failed_runtimes` | repeated [FailedRuntime](#failedruntime) |

## FailedRuntime

| Field | Type |
| --- | --- |
| `node` | string |
| `runtime` | string |

## GrantEntry

| Field | Type |
| --- | --- |
| `role` | [Role](#role) |
| `node` | string |
| `stack` | string |

## Health

- `HEALTH_UNSPECIFIED` (0)
- `HEALTH_HEALTHY` (1)
- `HEALTH_UNHEALTHY` (2)

## HostSleep

| Field | Type |
| --- | --- |
| `after` | google.protobuf.Duration |
| `ignored` | repeated string |
| `obstacles` | repeated string |
| `test` | [WakeTest](#waketest) |

## Link

| Field | Type |
| --- | --- |
| `name` | string |
| `workload` | string |
| `port` | uint32 |
| `problem` | string |

## Move

| Field | Type |
| --- | --- |
| `from` | string |
| `to` | string |
| `state` | [MoveState](#movestate) |
| `error` | string |
| `changed_at` | google.protobuf.Timestamp |
| `old_directories` | repeated string |

## MoveState

- `MOVE_STATE_UNSPECIFIED` (0)
- `MOVE_STATE_BACKING_UP` (1)
- `MOVE_STATE_STOPPING` (2)
- `MOVE_STATE_COPYING` (3)
- `MOVE_STATE_STARTING` (4)
- `MOVE_STATE_RETURNING` (5)
- `MOVE_STATE_SUCCEEDED` (6)
- `MOVE_STATE_FAILED` (7)

## Node

| Field | Type |
| --- | --- |
| `id` | string |
| `name` | string |
| `approved` | bool |
| `fingerprint` | string |
| `connectivity` | [Connectivity](#connectivity) |
| `ready` | bool |
| `reasons` | repeated string |
| `last_heartbeat_age` | google.protobuf.Duration |
| `announced_sleep_at` | google.protobuf.Timestamp |
| `agent_version` | string |
| `memory_bytes` | int64 |
| `addresses` | repeated string |
| `operating_system` | string |
| `snapshot_at` | google.protobuf.Timestamp |
| `refused_machine` | string |
| `build_limits` | [BuildLimits](#buildlimits) |
| `default_build_limits` | [BuildLimits](#buildlimits) |
| `sleep` | [HostSleep](#hostsleep) |

## NodeServiceListRequest

Empty message.

## NodeServiceListResponse

| Field | Type |
| --- | --- |
| `nodes` | repeated [Node](#node) |

## ObservedState

- `OBSERVED_STATE_UNSPECIFIED` (0)
- `OBSERVED_STATE_UNKNOWN` (1)
- `OBSERVED_STATE_MISSING` (2)
- `OBSERVED_STATE_CREATED` (3)
- `OBSERVED_STATE_STOPPED` (4)
- `OBSERVED_STATE_RUNNING` (5)
- `OBSERVED_STATE_PAUSED` (6)
- `OBSERVED_STATE_STOPPING` (7)
- `OBSERVED_STATE_CRASHED` (8)
- `OBSERVED_STATE_OTHER` (9)

## Preview

| Field | Type |
| --- | --- |
| `stack` | string |
| `pull_request` | int32 |
| `title` | string |
| `repository` | string |
| `closed` | bool |
| `problem` | string |
| `url` | string |

## Role

- `ROLE_UNSPECIFIED` (0)
- `ROLE_VIEWER` (1)
- `ROLE_OPERATOR` (2)
- `ROLE_ADMIN` (3)

## Stack

| Field | Type |
| --- | --- |
| `name` | string |
| `node` | string |
| `revision` | uint64 |
| `workloads` | repeated [Workload](#workload) |
| `volumes` | repeated [Volume](#volume) |
| `move` | [Move](#move) |
| `links` | repeated [Link](#link) |
| `previews` | repeated [Preview](#preview) |
| `preview_of` | string |
| `maximum_previews` | int32 |
| `previews_problem` | string |
| `replace_on_unreachable` | bool |
| `conversion` | [Conversion](#conversion) |

## StackServiceListRequest

Empty message.

## StackServiceListResponse

| Field | Type |
| --- | --- |
| `stacks` | repeated [Stack](#stack) |

## Summary

- `SUMMARY_UNSPECIFIED` (0)
- `SUMMARY_RUNNING` (1)
- `SUMMARY_STOPPED` (2)
- `SUMMARY_WORKING` (3)
- `SUMMARY_WAITING` (4)
- `SUMMARY_UNHEALTHY` (5)
- `SUMMARY_BLOCKED` (6)
- `SUMMARY_UNKNOWN` (7)
- `SUMMARY_ASLEEP` (8)
- `SUMMARY_READY` (9)
- `SUMMARY_FAILED` (10)

## Task

| Field | Type |
| --- | --- |
| `schedule` | string |
| `timeout` | google.protobuf.Duration |

## TaskRun

| Field | Type |
| --- | --- |
| `wanted_at` | google.protobuf.Timestamp |
| `started_at` | google.protobuf.Timestamp |
| `finished_at` | google.protobuf.Timestamp |
| `problem` | string |

## TaskStatus

| Field | Type |
| --- | --- |
| `next_at` | google.protobuf.Timestamp |
| `missed_at` | google.protobuf.Timestamp |
| `last` | [TaskRun](#taskrun) |

## Volume

| Field | Type |
| --- | --- |
| `name` | string |
| `directory` | string |
| `filesystem_uuid` | string |
| `existing` | string |
| `preview` | bool |

## WakeTest

| Field | Type |
| --- | --- |
| `running` | bool |
| `at` | google.protobuf.Timestamp |
| `took` | google.protobuf.Duration |
| `problem` | string |

## WhoAmIRequest

Empty message.

## WhoAmIResponse

| Field | Type |
| --- | --- |
| `device` | [Device](#device) |
| `authority_id` | string |
| `controller_version` | string |

## Workload

| Field | Type |
| --- | --- |
| `id` | string |
| `stack` | string |
| `name` | string |
| `node` | string |
| `kind` | [WorkloadKind](#workloadkind) |
| `desired` | [DesiredState](#desiredstate) |
| `generation` | uint64 |
| `summary` | [Summary](#summary) |
| `advice` | string |
| `status` | [WorkloadStatus](#workloadstatus) |
| `fresh` | bool |
| `age` | google.protobuf.Duration |
| `image` | string |
| `memory_bytes` | int64 |
| `has_ssh` | bool |
| `secret_changed` | bool |
| `warning` | string |
| `freeze_after` | google.protobuf.Duration |
| `ssh_user` | string |
| `ssh_port` | uint32 |
| `url` | string |
| `stop_after` | google.protobuf.Duration |
| `isolated` | bool |
| `public_url` | string |
| `public_problem` | string |
| `existing` | bool |
| `task` | [Task](#task) |
| `old_nodes` | repeated string |

## WorkloadKind

- `WORKLOAD_KIND_UNSPECIFIED` (0)
- `WORKLOAD_KIND_CONTAINER` (1)
- `WORKLOAD_KIND_VM` (2)

## WorkloadServiceListRequest

| Field | Type |
| --- | --- |
| `stack` | string |

## WorkloadServiceListResponse

| Field | Type |
| --- | --- |
| `workloads` | repeated [Workload](#workload) |

## WorkloadStatus

| Field | Type |
| --- | --- |
| `workload_id` | string |
| `accepted_generation` | uint64 |
| `observed_generation` | uint64 |
| `converged` | bool |
| `state` | [ObservedState](#observedstate) |
| `raw_state` | string |
| `health` | [Health](#health) |
| `action` | string |
| `blocked` | bool |
| `reason` | string |
| `detail` | string |
| `operation_id` | string |
| `runtime_id` | string |
| `instance_generation` | uint64 |
| `exit_code` | int32 |
| `started_at` | google.protobuf.Timestamp |
| `image_digest` | string |
| `secret_versions` | map of string to uint64 |
| `memory_bytes` | int64 |
| `image_volumes` | repeated string |
| `lease_id` | string |
| `awake_until` | google.protobuf.Timestamp |
| `task` | [TaskStatus](#taskstatus) |
| `calls` | repeated [CallStatus](#callstatus) |
| `preparation_id` | string |
| `preparation_result` | string |
