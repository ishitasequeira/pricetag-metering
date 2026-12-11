use sha2::{Digest, Sha256};

use super::utils::escape;
use super::{Identity, Resource};

pub fn resource_hash(resource: &Resource) -> String {
    let mut keys: Vec<&str> = resource.keys().copied().collect();
    keys.sort_unstable();

    let seq = keys
        .iter()
        .map(|k| format!("{}={}", escape(k), escape(resource[*k])))
        .collect::<Vec<_>>()
        .join("|");

    let digest = Sha256::digest(seq.as_bytes());
    digest[..8].iter().map(|b| format!("{b:02x}")).collect()
}

#[derive(Debug, PartialEq, Eq)]
pub struct AdmissionKeys {
    keys: Vec<String>,
}

impl AdmissionKeys {
    pub fn all(&self) -> &[String] {
        &self.keys
    }
}

/// build_admission_keys produces the Redis keys for one (identity, resource)
/// pair. One key per subject plus one tenant key (always present). Key shape:
/// `ai-metering:{tenant}:admit:{kind}:{id}:{resource_hash}`.
pub fn build_admission_keys(tenant_id: &str, identity: &Identity, resource: &Resource) -> AdmissionKeys {
    let hash = resource_hash(resource);

    let mut keys: Vec<String> = identity
        .subjects
        .iter()
        .filter(|s| !s.id.is_empty())
        .map(|s| format!("ai-metering:{tenant_id}:admit:{}:{}:{hash}", s.kind, s.id))
        .collect();

    keys.push(format!("ai-metering:{tenant_id}:admit:tenant:{tenant_id}:{hash}"));

    AdmissionKeys { keys }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::admission::Subject;

    fn resource<'a>(pairs: &'a [(&'a str, &'a str)]) -> Resource<'a> {
        pairs.iter().copied().collect()
    }

    fn subject(kind: &str, id: &str) -> Subject {
        Subject {
            kind: kind.to_string(),
            id: id.to_string(),
        }
    }

    #[test]
    fn resource_hash_matches_go() {
        assert_eq!(
            resource_hash(&resource(&[("model", "claude-sonnet-5-5"), ("provider", "anthropic")])),
            "8bd52968850872af"
        );
        assert_eq!(
            resource_hash(&resource(&[("model", "granite-3.3-8b"), ("provider", "ibm")])),
            "beea25129068c3ed"
        );
    }

    #[test]
    fn resource_hash_is_order_independent() {
        let r1 = resource(&[("model", "claude-sonnet-5-5"), ("provider", "anthropic")]);
        let r2 = resource(&[("provider", "anthropic"), ("model", "claude-sonnet-5-5")]);
        assert_eq!(resource_hash(&r1), resource_hash(&r2));
    }

    #[test]
    fn resource_hash_escapes_delimiters() {
        let h3 = resource_hash(&resource(&[("a", "b|c=d")]));
        let h4 = resource_hash(&resource(&[("a", "b"), ("c", "d")]));
        assert_eq!(h3, "721039bd3717cc71");
        assert_eq!(h4, "507e4871f0d5e620");
        assert_ne!(h3, h4);
    }

    #[test]
    fn build_admission_keys_all_subjects() {
        let id = Identity {
            tenant: "acme-corp".to_string(),
            subjects: vec![
                subject("user", "alice"),
                subject("group", "research/engineering"),
                subject("group", "research/ml-team"),
                subject("organization", "research"),
            ],
        };
        let res = resource(&[("model", "claude-sonnet-5-5"), ("provider", "anthropic")]);
        let hash = resource_hash(&res);
        let keys = build_admission_keys("acme-corp", &id, &res);

        assert_eq!(
            keys.all(),
            &[
                format!("ai-metering:acme-corp:admit:user:alice:{hash}"),
                format!("ai-metering:acme-corp:admit:group:research/engineering:{hash}"),
                format!("ai-metering:acme-corp:admit:group:research/ml-team:{hash}"),
                format!("ai-metering:acme-corp:admit:organization:research:{hash}"),
                format!("ai-metering:acme-corp:admit:tenant:acme-corp:{hash}"),
            ]
        );
    }

    #[test]
    fn build_admission_keys_skips_empty_id() {
        let id = Identity {
            tenant: "acme-corp".to_string(),
            subjects: vec![
                subject("user", ""),
                subject("group", "data-science"),
            ],
        };
        let res = resource(&[("model", "granite-3.3-8b"), ("provider", "ibm")]);
        let keys = build_admission_keys("acme-corp", &id, &res);

        assert_eq!(keys.all().len(), 2);
        assert!(keys.all()[0].contains(":group:data-science:"));
        assert!(keys.all()[1].contains(":tenant:acme-corp:"));
    }

    #[test]
    fn build_admission_keys_no_subjects() {
        let id = Identity {
            tenant: "acme-corp".to_string(),
            subjects: vec![],
        };
        let keys = build_admission_keys("acme-corp", &id, &resource(&[("model", "m1")]));

        assert_eq!(keys.all().len(), 1);
        assert!(keys.all()[0].contains(":tenant:acme-corp:"));
    }

    #[test]
    fn build_admission_keys_custom_kind() {
        let id = Identity {
            tenant: "acme-corp".to_string(),
            subjects: vec![subject("subscription", "sub-123")],
        };
        let res = resource(&[("model", "m1")]);
        let hash = resource_hash(&res);
        let keys = build_admission_keys("acme-corp", &id, &res);

        assert_eq!(
            keys.all(),
            &[
                format!("ai-metering:acme-corp:admit:subscription:sub-123:{hash}"),
                format!("ai-metering:acme-corp:admit:tenant:acme-corp:{hash}"),
            ]
        );
    }
}
