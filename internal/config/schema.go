package config

import (
	"bytes"
	"encoding/json"
)

// schemaJSON is the canonical JSON Schema for a ResiliencePolicy document.
// It is hand-written (not generated from the Go types) so it can stay
// stable, well-described, and free of Go reflection artifacts; the
// `pg-resilience schema` command prints exactly this document.
//
// Constraints here are the declarative subset of the validation pipeline
// (types, enums, required fields, "exactly one of"). Cross-field and
// semantic rules (objectives referencing scenarios, selector domains,
// credential hygiene) live in semantic.go because they need the whole
// document in view.
//
// The key order is deliberate: it is the printed order.
const schemaJSON = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://github.com/mnantu/plumb/schemas/resilience-policy.json",
  "title": "ResiliencePolicy",
  "description": "A plumb resilience policy: the failure scenarios to test, the RPO/RTO objectives, and the declared topology the static rules reason about.",
  "type": "object",
  "required": ["apiVersion", "kind", "metadata", "cluster", "scenarios", "objectives"],
  "additionalProperties": false,
  "properties": {
    "apiVersion": {
      "const": "plumb/v1alpha1",
      "description": "Shared plumb policy envelope version."
    },
    "kind": {
      "const": "ResiliencePolicy",
      "description": "Policy kind; identifies the plumb tool this policy belongs to."
    },
    "metadata": {
      "type": "object",
      "required": ["name"],
      "additionalProperties": false,
      "properties": {
        "name": {
          "type": "string",
          "minLength": 1,
          "description": "Cluster name this policy is about. Used in reports."
        },
        "environment": {
          "type": "string",
          "description": "Environment label (e.g. prod, staging). Drills refuse to run outside their allowed_environments."
        }
      }
    },
    "cluster": {
      "type": "object",
      "additionalProperties": false,
      "properties": {
        "failover_manager": {
          "type": "string",
          "enum": ["patroni"],
          "description": "The component that performs failover. Default: patroni."
        },
        "primary_placement": {
          "type": "string",
          "enum": ["any", "current"],
          "description": "How zone-loss cases are evaluated with respect to where the primary sits. any (default, conservative): every zone-loss case is evaluated as if the primary were in the lost zone. current: the primary is evaluated at its declared node."
        },
        "discover": {
          "type": "object",
          "additionalProperties": false,
          "description": "How M2+ discovers the live topology. M1 validates the shape and credential hygiene but does not connect.",
          "properties": {
            "postgres": {
              "type": "object",
              "required": ["dsn"],
              "additionalProperties": false,
              "description": "The monitoring connection (least-privilege role, read-only).",
              "properties": {
                "dsn": {
                  "type": "string",
                  "minLength": 1,
                  "description": "Connection string. Credentials must be a ${ENV_VAR} reference or an external file; inline credentials are a validation error."
                }
              }
            },
            "patroni": {
              "type": "object",
              "required": ["endpoints"],
              "additionalProperties": false,
              "properties": {
                "endpoints": {
                  "type": "array",
                  "minItems": 1,
                  "items": { "type": "string" },
                  "description": "Patroni REST API endpoints."
                }
              }
            },
            "etcd": {
              "type": "object",
              "required": ["endpoints"],
              "additionalProperties": false,
              "properties": {
                "endpoints": {
                  "type": "array",
                  "minItems": 1,
                  "items": { "type": "string" },
                  "description": "etcd (DCS) endpoints."
                }
              }
            },
            "kubernetes": {
              "type": "object",
              "required": ["enabled"],
              "additionalProperties": false,
              "properties": {
                "enabled": {
                  "$ref": "#/$defs/bool",
                  "description": "Whether to discover cluster membership from Kubernetes."
                }
              }
            }
          }
        },
        "failure_domains": {
          "type": "object",
          "required": ["zone"],
          "additionalProperties": false,
          "properties": {
            "zone": {
              "type": "object",
              "required": ["from"],
              "additionalProperties": false,
              "properties": {
                "from": {
                  "type": "string",
                  "enum": ["static", "node_label"],
                  "description": "static: read the zone from map. node_label: read it from the label named by label."
                },
                "map": {
                  "type": "object",
                  "additionalProperties": { "type": "string" },
                  "description": "node name -> zone. Used when from is static."
                },
                "label": {
                  "type": "string",
                  "description": "The node label holding the zone. Used when from is node_label."
                }
              }
            }
          }
        },
        "extra_components": {
          "type": "array",
          "description": "Components on the failure path that discovery cannot see (e.g. a pgbouncer fronting the cluster).",
          "items": {
            "type": "object",
            "required": ["name"],
            "additionalProperties": false,
            "properties": {
              "name": { "type": "string", "minLength": 1 },
              "kind": {
                "type": "string",
                "description": "Component kind (e.g. pgbouncer)."
              },
              "instances": {
                "type": "object",
                "additionalProperties": { "type": "integer", "minimum": 0 },
                "description": "zone -> instance count."
              },
              "failover_timing": { "$ref": "#/$defs/failover_timing" }
            }
          }
        },
        "declared": {
          "type": "object",
          "required": ["nodes"],
          "additionalProperties": false,
          "description": "The declared topology M1 rules reason about: nodes and zones, the etcd voters, the replication (write-route) configuration, the failover timing, and the routers on the write path. An absent optional block means that aspect is not declared (e.g. no consensus block means DCS-placement rules do not apply).",
          "properties": {
            "nodes": {
              "type": "array",
              "minItems": 1,
              "items": {
                "type": "object",
                "required": ["name", "zone", "role"],
                "additionalProperties": false,
                "properties": {
                  "name": { "type": "string", "minLength": 1 },
                  "zone": { "type": "string", "minLength": 1 },
                  "role": {
                    "type": "string",
                    "enum": ["primary", "standby"],
                    "description": "The role this node plays. Exactly one node should be primary."
                  },
                  "tags": {
                    "type": "array",
                    "items": { "type": "string" },
                    "description": "Patroni member tags (e.g. nofailover, nosync)."
                  }
                }
              }
            },
            "replication": {
              "type": "object",
              "additionalProperties": false,
              "description": "The replication (write-route) configuration.",
              "properties": {
                "synchronous_commit": {
                  "type": "string",
                  "enum": ["off", "local", "remote_write", "remote_apply", "on"],
                  "description": "The effective synchronous_commit level. Default: local (the Postgres default)."
                },
                "synchronous_standby_names": {
                  "type": "object",
                  "required": ["mode", "count"],
                  "additionalProperties": false,
                  "description": "The synchronous_standby_names clause.",
                  "properties": {
                    "mode": {
                      "type": "string",
                      "enum": ["quorum", "priority"],
                      "description": "quorum: ANY n. priority: FIRST n."
                    },
                    "count": { "type": "integer", "minimum": 1 },
                    "members": {
                      "type": "array",
                      "items": { "type": "string" },
                      "description": "The explicit standby list, in priority order. Empty means all eligible standbys are candidates."
                    }
                  }
                },
                "synchronous_mode": {
                  "$ref": "#/$defs/bool",
                  "description": "Patroni synchronous_mode toggle. Default: false."
                },
                "synchronous_mode_strict": {
                  "$ref": "#/$defs/bool",
                  "description": "Patroni synchronous_mode_strict: when true, the primary's writes stall instead of degrading to async if no synchronous standby is available. Default: false."
                }
              }
            },
            "failover": {
              "type": "object",
              "required": ["ttl", "loop_wait"],
              "additionalProperties": false,
              "description": "The failover-relevant timing configuration (Patroni).",
              "properties": {
                "ttl": {
                  "$ref": "#/$defs/duration",
                  "description": "Leader TTL: how long a member tolerates an unreachable DCS before considering itself leaderless."
                },
                "loop_wait": {
                  "$ref": "#/$defs/duration",
                  "description": "Patroni control-loop interval."
                },
                "retry_timeout": {
                  "$ref": "#/$defs/duration",
                  "description": "Bounds a single DCS operation. Default: 10s (Patroni default)."
                },
                "max_lag_on_failover": {
                  "$ref": "#/$defs/duration",
                  "description": "Refuses to promote a standby lagging more than this. Zero means no limit."
                },
                "failsafe_mode": {
                  "$ref": "#/$defs/bool",
                  "description": "Patroni failsafe mode: promote on DCS loss, best effort. Default: false."
                }
              }
            },
            "consensus": {
              "type": "array",
              "description": "The etcd (DCS) voters. If absent, DCS-placement rules do not apply.",
              "items": {
                "type": "object",
                "required": ["name", "zone"],
                "additionalProperties": false,
                "properties": {
                  "name": { "type": "string", "minLength": 1 },
                  "zone": { "type": "string", "minLength": 1 }
                }
              }
            },
            "routers": {
              "type": "array",
              "description": "Routers on the write path (e.g. pgbouncer), with the timing that bounds how fast they re-point.",
              "items": {
                "type": "object",
                "required": ["name", "kind", "instances", "failover_timing"],
                "additionalProperties": false,
                "properties": {
                  "name": { "type": "string", "minLength": 1 },
                  "kind": { "type": "string", "minLength": 1 },
                  "instances": {
                    "type": "object",
                    "minProperties": 1,
                    "additionalProperties": { "type": "integer", "minimum": 1 },
                    "description": "zone -> instance count."
                  },
                  "failover_timing": { "$ref": "#/$defs/failover_timing" }
                }
              }
            }
          }
        }
      }
    },
    "scenarios": {
      "type": "array",
      "minItems": 1,
      "description": "The named failure scenarios to test.",
      "items": {
        "type": "object",
        "required": ["name", "lose"],
        "additionalProperties": false,
        "properties": {
          "name": { "type": "string", "minLength": 1 },
          "lose": { "$ref": "#/$defs/lose" }
        }
      }
    },
    "objectives": {
      "type": "array",
      "minItems": 1,
      "description": "RPO/RTO targets per scenario.",
      "items": {
        "type": "object",
        "required": ["scenario"],
        "additionalProperties": false,
        "properties": {
          "scenario": {
            "type": "string",
            "minLength": 1,
            "description": "The scenario name this objective applies to. Must reference an existing scenario."
          },
          "rpo": { "$ref": "#/$defs/objective" },
          "rto": { "$ref": "#/$defs/objective" }
        }
      }
    },
    "evidence": {
      "type": "object",
      "additionalProperties": false,
      "description": "How later milestones gather evidence. M1 validates the shape.",
      "properties": {
        "replication_lag": {
          "type": "object",
          "additionalProperties": false,
          "properties": {
            "method": {
              "type": "string",
              "enum": ["lsn_timeline", "heartbeat_table"],
              "description": "How lag is measured. Default: lsn_timeline."
            },
            "sample_interval": {
              "$ref": "#/$defs/duration",
              "description": "Monitor sampling interval. Default: 250ms."
            },
            "window": {
              "$ref": "#/$defs/duration",
              "description": "The evidence window over which the statistic applies. Default: 14d."
            },
            "statistic": {
              "type": "string",
              "enum": ["max", "p99", "p999"],
              "description": "The statistic applied to the lag series. Default: max. A percentile cannot prove zero data loss, so rpo: 0s with a percentile is a warning."
            }
          }
        },
        "drills": {
          "type": "object",
          "additionalProperties": false,
          "properties": {
            "max_age": {
              "$ref": "#/$defs/duration",
              "description": "Stored drill evidence older than this is not used."
            },
            "min_load": {
              "type": "string",
              "description": "Minimum drill load, e.g. 0.8x_peak."
            },
            "invalidated_by": {
              "type": "array",
              "items": {
                "type": "string",
                "enum": ["topology", "failover_config", "replication_config", "router_config"]
              },
              "description": "Fingerprint categories that invalidate stored drill evidence."
            }
          }
        }
      }
    },
    "drills": {
      "type": "object",
      "additionalProperties": false,
      "description": "Fault-injection configuration (M3+). M1 validates the shape and the write-path/monitoring-DSN separation.",
      "properties": {
        "allowed_environments": {
          "type": "array",
          "items": { "type": "string" },
          "description": "Environments in which drills may run."
        },
        "injector": {
          "type": "string",
          "enum": ["docker", "ssh", "kubernetes", "aws_fis"]
        },
        "load": {
          "type": "object",
          "additionalProperties": false,
          "properties": {
            "workers": { "type": "integer", "minimum": 1 },
            "target_rate": {
              "type": "string",
              "description": "peak, or a rate like 2000/s."
            },
            "write_path": {
              "type": "string",
              "description": "The same route the application uses to write. It must not be the monitoring DSN."
            },
            "client": {
              "type": "object",
              "additionalProperties": false,
              "properties": {
                "connect_timeout": { "$ref": "#/$defs/duration" },
                "retry_backoff": { "$ref": "#/$defs/duration" }
              }
            }
          }
        },
        "abort_if": {
          "type": "object",
          "additionalProperties": false,
          "properties": {
            "max_duration": { "$ref": "#/$defs/duration" },
            "preflight_replica_lag_over": { "$ref": "#/$defs/duration" },
            "no_backup_within": { "$ref": "#/$defs/duration" }
          }
        }
      }
    },
    "report": {
      "type": "object",
      "additionalProperties": false,
      "properties": {
        "unknown_is": {
          "type": "string",
          "enum": ["fail", "warn", "pass"],
          "description": "How an all-unknown run maps to the exit code: fail (exit 1), warn (exit 2), pass (exit 0). Default: fail."
        }
      }
    },
    "limits": {
      "type": "object",
      "additionalProperties": false,
      "properties": {
        "max_cases": {
          "type": "integer",
          "minimum": 1,
          "description": "Caps scenario expansion. Default: 500. Exceeding the cap fails the run with a clear message rather than truncating silently."
        }
      }
    }
  },
  "$defs": {
    "duration": {
      "type": "string",
      "pattern": "^(0|([0-9]+(\\.[0-9]+)?(ns|us|µs|ms|s|m|h|d|w))+$)",
      "description": "A duration: a number or number of concatenated time units, e.g. 250ms, 30s, 1h30m, 14d, 90d."
    },
    "objective": {
      "description": "An RPO or RTO target: a duration, or the keyword derive (report the tightest value the configuration supports instead of checking one).",
      "anyOf": [
        { "$ref": "#/$defs/duration" },
        { "const": "derive" }
      ]
    },
    "bool": {
      "description": "A boolean. The YAML 1.2 words on/off and yes/no are accepted for familiarity with Patroni configuration.",
      "anyOf": [
        { "type": "boolean" },
        { "enum": ["on", "off", "yes", "no", "true", "false"] }
      ]
    },
    "lose": {
      "description": "A single loss selector, or an ordered list of them for compound scenarios (e.g. a zone plus one extra replica).",
      "anyOf": [
        { "$ref": "#/$defs/selector" },
        { "type": "array", "minItems": 1, "items": { "$ref": "#/$defs/selector" } }
      ]
    },
    "selector": {
      "type": "object",
      "additionalProperties": false,
      "description": "What a scenario loses. Exactly one of zone, node, or component; count is how many instances (default 1).",
      "properties": {
        "zone": {
          "type": "string",
          "description": "any, or a zone name."
        },
        "node": {
          "type": "string",
          "description": "primary, replica, any, or a node name."
        },
        "component": {
          "type": "string",
          "description": "A component kind (e.g. router, etcd)."
        },
        "count": {
          "type": "integer",
          "minimum": 1
        }
      },
      "oneOf": [
        {
          "required": ["zone"],
          "not": { "anyOf": [{ "required": ["node"] }, { "required": ["component"] }] }
        },
        {
          "required": ["node"],
          "not": { "anyOf": [{ "required": ["zone"] }, { "required": ["component"] }] }
        },
        {
          "required": ["component"],
          "not": { "anyOf": [{ "required": ["zone"] }, { "required": ["node"] }] }
        }
      ]
    },
    "failover_timing": {
      "type": "object",
      "required": ["health_check_interval", "dns_ttl"],
      "additionalProperties": false,
      "properties": {
        "health_check_interval": {
          "$ref": "#/$defs/duration",
          "description": "How often the router health-checks the target."
        },
        "dns_ttl": {
          "$ref": "#/$defs/duration",
          "description": "The DNS TTL clients must wait for the new target to propagate."
        }
      }
    }
  }
}
`

// SchemaJSON returns the canonical JSON Schema for a ResiliencePolicy,
// pretty-printed. The byte order is stable and is what `pg-resilience
// schema` prints.
func SchemaJSON() []byte {
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(schemaJSON), "", "  "); err != nil {
		// schemaJSON is a compile-time constant; this cannot fail.
		panic(err)
	}
	return buf.Bytes()
}
