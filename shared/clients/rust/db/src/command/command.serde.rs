// @generated
impl serde::Serialize for ApplyCommandDecisionsRequest {
    #[allow(deprecated)]
    fn serialize<S>(&self, serializer: S) -> std::result::Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        use serde::ser::SerializeStruct;
        let mut len = 0;
        if !self.module_id.is_empty() {
            len += 1;
        }
        if !self.decisions.is_empty() {
            len += 1;
        }
        let mut struct_ser = serializer.serialize_struct("command.ApplyCommandDecisionsRequest", len)?;
        if !self.module_id.is_empty() {
            struct_ser.serialize_field("moduleId", &self.module_id)?;
        }
        if !self.decisions.is_empty() {
            struct_ser.serialize_field("decisions", &self.decisions)?;
        }
        struct_ser.end()
    }
}
impl<'de> serde::Deserialize<'de> for ApplyCommandDecisionsRequest {
    #[allow(deprecated)]
    fn deserialize<D>(deserializer: D) -> std::result::Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        const FIELDS: &[&str] = &[
            "module_id",
            "moduleId",
            "decisions",
        ];

        #[allow(clippy::enum_variant_names)]
        enum GeneratedField {
            ModuleId,
            Decisions,
        }
        impl<'de> serde::Deserialize<'de> for GeneratedField {
            fn deserialize<D>(deserializer: D) -> std::result::Result<GeneratedField, D::Error>
            where
                D: serde::Deserializer<'de>,
            {
                struct GeneratedVisitor;

                impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
                    type Value = GeneratedField;

                    fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                        write!(formatter, "expected one of: {:?}", &FIELDS)
                    }

                    #[allow(unused_variables)]
                    fn visit_str<E>(self, value: &str) -> std::result::Result<GeneratedField, E>
                    where
                        E: serde::de::Error,
                    {
                        match value {
                            "moduleId" | "module_id" => Ok(GeneratedField::ModuleId),
                            "decisions" => Ok(GeneratedField::Decisions),
                            _ => Err(serde::de::Error::unknown_field(value, FIELDS)),
                        }
                    }
                }
                deserializer.deserialize_identifier(GeneratedVisitor)
            }
        }
        struct GeneratedVisitor;
        impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
            type Value = ApplyCommandDecisionsRequest;

            fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                formatter.write_str("struct command.ApplyCommandDecisionsRequest")
            }

            fn visit_map<V>(self, mut map_: V) -> std::result::Result<ApplyCommandDecisionsRequest, V::Error>
                where
                    V: serde::de::MapAccess<'de>,
            {
                let mut module_id__ = None;
                let mut decisions__ = None;
                while let Some(k) = map_.next_key()? {
                    match k {
                        GeneratedField::ModuleId => {
                            if module_id__.is_some() {
                                return Err(serde::de::Error::duplicate_field("moduleId"));
                            }
                            module_id__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Decisions => {
                            if decisions__.is_some() {
                                return Err(serde::de::Error::duplicate_field("decisions"));
                            }
                            decisions__ = Some(map_.next_value()?);
                        }
                    }
                }
                Ok(ApplyCommandDecisionsRequest {
                    module_id: module_id__.unwrap_or_default(),
                    decisions: decisions__.unwrap_or_default(),
                })
            }
        }
        deserializer.deserialize_struct("command.ApplyCommandDecisionsRequest", FIELDS, GeneratedVisitor)
    }
}
impl serde::Serialize for Command {
    #[allow(deprecated)]
    fn serialize<S>(&self, serializer: S) -> std::result::Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        use serde::ser::SerializeStruct;
        let mut len = 0;
        if !self.id.is_empty() {
            len += 1;
        }
        if !self.command.is_empty() {
            len += 1;
        }
        if self.cooldown != 0 {
            len += 1;
        }
        if self.priority != 0 {
            len += 1;
        }
        if self.enabled {
            len += 1;
        }
        if self.created_at.is_some() {
            len += 1;
        }
        if !self.created_by_type.is_empty() {
            len += 1;
        }
        if !self.created_by_ref.is_empty() {
            len += 1;
        }
        if !self.visibility.is_empty() {
            len += 1;
        }
        if !self.group_ids.is_empty() {
            len += 1;
        }
        if !self.usernames.is_empty() {
            len += 1;
        }
        if !self.argument_pattern.is_empty() {
            len += 1;
        }
        if !self.actions_json.is_empty() {
            len += 1;
        }
        if !self.workflow_id.is_empty() {
            len += 1;
        }
        if !self.steps_json.is_empty() {
            len += 1;
        }
        if !self.workflow_error.is_empty() {
            len += 1;
        }
        if !self.manifest_id.is_empty() {
            len += 1;
        }
        if !self.additions.is_empty() {
            len += 1;
        }
        if !self.waiting_for.is_empty() {
            len += 1;
        }
        let mut struct_ser = serializer.serialize_struct("command.Command", len)?;
        if !self.id.is_empty() {
            struct_ser.serialize_field("id", &self.id)?;
        }
        if !self.command.is_empty() {
            struct_ser.serialize_field("command", &self.command)?;
        }
        if self.cooldown != 0 {
            struct_ser.serialize_field("cooldown", &self.cooldown)?;
        }
        if self.priority != 0 {
            struct_ser.serialize_field("priority", &self.priority)?;
        }
        if self.enabled {
            struct_ser.serialize_field("enabled", &self.enabled)?;
        }
        if let Some(v) = self.created_at.as_ref() {
            struct_ser.serialize_field("createdAt", v)?;
        }
        if !self.created_by_type.is_empty() {
            struct_ser.serialize_field("createdByType", &self.created_by_type)?;
        }
        if !self.created_by_ref.is_empty() {
            struct_ser.serialize_field("createdByRef", &self.created_by_ref)?;
        }
        if !self.visibility.is_empty() {
            struct_ser.serialize_field("visibility", &self.visibility)?;
        }
        if !self.group_ids.is_empty() {
            struct_ser.serialize_field("groupIds", &self.group_ids)?;
        }
        if !self.usernames.is_empty() {
            struct_ser.serialize_field("usernames", &self.usernames)?;
        }
        if !self.argument_pattern.is_empty() {
            struct_ser.serialize_field("argumentPattern", &self.argument_pattern)?;
        }
        if !self.actions_json.is_empty() {
            struct_ser.serialize_field("actionsJson", &self.actions_json)?;
        }
        if !self.workflow_id.is_empty() {
            struct_ser.serialize_field("workflowId", &self.workflow_id)?;
        }
        if !self.steps_json.is_empty() {
            struct_ser.serialize_field("stepsJson", &self.steps_json)?;
        }
        if !self.workflow_error.is_empty() {
            struct_ser.serialize_field("workflowError", &self.workflow_error)?;
        }
        if !self.manifest_id.is_empty() {
            struct_ser.serialize_field("manifestId", &self.manifest_id)?;
        }
        if !self.additions.is_empty() {
            struct_ser.serialize_field("additions", &self.additions)?;
        }
        if !self.waiting_for.is_empty() {
            struct_ser.serialize_field("waitingFor", &self.waiting_for)?;
        }
        struct_ser.end()
    }
}
impl<'de> serde::Deserialize<'de> for Command {
    #[allow(deprecated)]
    fn deserialize<D>(deserializer: D) -> std::result::Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        const FIELDS: &[&str] = &[
            "id",
            "command",
            "cooldown",
            "priority",
            "enabled",
            "created_at",
            "createdAt",
            "created_by_type",
            "createdByType",
            "created_by_ref",
            "createdByRef",
            "visibility",
            "group_ids",
            "groupIds",
            "usernames",
            "argument_pattern",
            "argumentPattern",
            "actions_json",
            "actionsJson",
            "workflow_id",
            "workflowId",
            "steps_json",
            "stepsJson",
            "workflow_error",
            "workflowError",
            "manifest_id",
            "manifestId",
            "additions",
            "waiting_for",
            "waitingFor",
        ];

        #[allow(clippy::enum_variant_names)]
        enum GeneratedField {
            Id,
            Command,
            Cooldown,
            Priority,
            Enabled,
            CreatedAt,
            CreatedByType,
            CreatedByRef,
            Visibility,
            GroupIds,
            Usernames,
            ArgumentPattern,
            ActionsJson,
            WorkflowId,
            StepsJson,
            WorkflowError,
            ManifestId,
            Additions,
            WaitingFor,
        }
        impl<'de> serde::Deserialize<'de> for GeneratedField {
            fn deserialize<D>(deserializer: D) -> std::result::Result<GeneratedField, D::Error>
            where
                D: serde::Deserializer<'de>,
            {
                struct GeneratedVisitor;

                impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
                    type Value = GeneratedField;

                    fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                        write!(formatter, "expected one of: {:?}", &FIELDS)
                    }

                    #[allow(unused_variables)]
                    fn visit_str<E>(self, value: &str) -> std::result::Result<GeneratedField, E>
                    where
                        E: serde::de::Error,
                    {
                        match value {
                            "id" => Ok(GeneratedField::Id),
                            "command" => Ok(GeneratedField::Command),
                            "cooldown" => Ok(GeneratedField::Cooldown),
                            "priority" => Ok(GeneratedField::Priority),
                            "enabled" => Ok(GeneratedField::Enabled),
                            "createdAt" | "created_at" => Ok(GeneratedField::CreatedAt),
                            "createdByType" | "created_by_type" => Ok(GeneratedField::CreatedByType),
                            "createdByRef" | "created_by_ref" => Ok(GeneratedField::CreatedByRef),
                            "visibility" => Ok(GeneratedField::Visibility),
                            "groupIds" | "group_ids" => Ok(GeneratedField::GroupIds),
                            "usernames" => Ok(GeneratedField::Usernames),
                            "argumentPattern" | "argument_pattern" => Ok(GeneratedField::ArgumentPattern),
                            "actionsJson" | "actions_json" => Ok(GeneratedField::ActionsJson),
                            "workflowId" | "workflow_id" => Ok(GeneratedField::WorkflowId),
                            "stepsJson" | "steps_json" => Ok(GeneratedField::StepsJson),
                            "workflowError" | "workflow_error" => Ok(GeneratedField::WorkflowError),
                            "manifestId" | "manifest_id" => Ok(GeneratedField::ManifestId),
                            "additions" => Ok(GeneratedField::Additions),
                            "waitingFor" | "waiting_for" => Ok(GeneratedField::WaitingFor),
                            _ => Err(serde::de::Error::unknown_field(value, FIELDS)),
                        }
                    }
                }
                deserializer.deserialize_identifier(GeneratedVisitor)
            }
        }
        struct GeneratedVisitor;
        impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
            type Value = Command;

            fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                formatter.write_str("struct command.Command")
            }

            fn visit_map<V>(self, mut map_: V) -> std::result::Result<Command, V::Error>
                where
                    V: serde::de::MapAccess<'de>,
            {
                let mut id__ = None;
                let mut command__ = None;
                let mut cooldown__ = None;
                let mut priority__ = None;
                let mut enabled__ = None;
                let mut created_at__ = None;
                let mut created_by_type__ = None;
                let mut created_by_ref__ = None;
                let mut visibility__ = None;
                let mut group_ids__ = None;
                let mut usernames__ = None;
                let mut argument_pattern__ = None;
                let mut actions_json__ = None;
                let mut workflow_id__ = None;
                let mut steps_json__ = None;
                let mut workflow_error__ = None;
                let mut manifest_id__ = None;
                let mut additions__ = None;
                let mut waiting_for__ = None;
                while let Some(k) = map_.next_key()? {
                    match k {
                        GeneratedField::Id => {
                            if id__.is_some() {
                                return Err(serde::de::Error::duplicate_field("id"));
                            }
                            id__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Command => {
                            if command__.is_some() {
                                return Err(serde::de::Error::duplicate_field("command"));
                            }
                            command__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Cooldown => {
                            if cooldown__.is_some() {
                                return Err(serde::de::Error::duplicate_field("cooldown"));
                            }
                            cooldown__ = 
                                Some(map_.next_value::<::pbjson::private::NumberDeserialize<_>>()?.0)
                            ;
                        }
                        GeneratedField::Priority => {
                            if priority__.is_some() {
                                return Err(serde::de::Error::duplicate_field("priority"));
                            }
                            priority__ = 
                                Some(map_.next_value::<::pbjson::private::NumberDeserialize<_>>()?.0)
                            ;
                        }
                        GeneratedField::Enabled => {
                            if enabled__.is_some() {
                                return Err(serde::de::Error::duplicate_field("enabled"));
                            }
                            enabled__ = Some(map_.next_value()?);
                        }
                        GeneratedField::CreatedAt => {
                            if created_at__.is_some() {
                                return Err(serde::de::Error::duplicate_field("createdAt"));
                            }
                            created_at__ = map_.next_value()?;
                        }
                        GeneratedField::CreatedByType => {
                            if created_by_type__.is_some() {
                                return Err(serde::de::Error::duplicate_field("createdByType"));
                            }
                            created_by_type__ = Some(map_.next_value()?);
                        }
                        GeneratedField::CreatedByRef => {
                            if created_by_ref__.is_some() {
                                return Err(serde::de::Error::duplicate_field("createdByRef"));
                            }
                            created_by_ref__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Visibility => {
                            if visibility__.is_some() {
                                return Err(serde::de::Error::duplicate_field("visibility"));
                            }
                            visibility__ = Some(map_.next_value()?);
                        }
                        GeneratedField::GroupIds => {
                            if group_ids__.is_some() {
                                return Err(serde::de::Error::duplicate_field("groupIds"));
                            }
                            group_ids__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Usernames => {
                            if usernames__.is_some() {
                                return Err(serde::de::Error::duplicate_field("usernames"));
                            }
                            usernames__ = Some(map_.next_value()?);
                        }
                        GeneratedField::ArgumentPattern => {
                            if argument_pattern__.is_some() {
                                return Err(serde::de::Error::duplicate_field("argumentPattern"));
                            }
                            argument_pattern__ = Some(map_.next_value()?);
                        }
                        GeneratedField::ActionsJson => {
                            if actions_json__.is_some() {
                                return Err(serde::de::Error::duplicate_field("actionsJson"));
                            }
                            actions_json__ = Some(map_.next_value()?);
                        }
                        GeneratedField::WorkflowId => {
                            if workflow_id__.is_some() {
                                return Err(serde::de::Error::duplicate_field("workflowId"));
                            }
                            workflow_id__ = Some(map_.next_value()?);
                        }
                        GeneratedField::StepsJson => {
                            if steps_json__.is_some() {
                                return Err(serde::de::Error::duplicate_field("stepsJson"));
                            }
                            steps_json__ = Some(map_.next_value()?);
                        }
                        GeneratedField::WorkflowError => {
                            if workflow_error__.is_some() {
                                return Err(serde::de::Error::duplicate_field("workflowError"));
                            }
                            workflow_error__ = Some(map_.next_value()?);
                        }
                        GeneratedField::ManifestId => {
                            if manifest_id__.is_some() {
                                return Err(serde::de::Error::duplicate_field("manifestId"));
                            }
                            manifest_id__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Additions => {
                            if additions__.is_some() {
                                return Err(serde::de::Error::duplicate_field("additions"));
                            }
                            additions__ = Some(map_.next_value()?);
                        }
                        GeneratedField::WaitingFor => {
                            if waiting_for__.is_some() {
                                return Err(serde::de::Error::duplicate_field("waitingFor"));
                            }
                            waiting_for__ = Some(map_.next_value()?);
                        }
                    }
                }
                Ok(Command {
                    id: id__.unwrap_or_default(),
                    command: command__.unwrap_or_default(),
                    cooldown: cooldown__.unwrap_or_default(),
                    priority: priority__.unwrap_or_default(),
                    enabled: enabled__.unwrap_or_default(),
                    created_at: created_at__,
                    created_by_type: created_by_type__.unwrap_or_default(),
                    created_by_ref: created_by_ref__.unwrap_or_default(),
                    visibility: visibility__.unwrap_or_default(),
                    group_ids: group_ids__.unwrap_or_default(),
                    usernames: usernames__.unwrap_or_default(),
                    argument_pattern: argument_pattern__.unwrap_or_default(),
                    actions_json: actions_json__.unwrap_or_default(),
                    workflow_id: workflow_id__.unwrap_or_default(),
                    steps_json: steps_json__.unwrap_or_default(),
                    workflow_error: workflow_error__.unwrap_or_default(),
                    manifest_id: manifest_id__.unwrap_or_default(),
                    additions: additions__.unwrap_or_default(),
                    waiting_for: waiting_for__.unwrap_or_default(),
                })
            }
        }
        deserializer.deserialize_struct("command.Command", FIELDS, GeneratedVisitor)
    }
}
impl serde::Serialize for CommandAddition {
    #[allow(deprecated)]
    fn serialize<S>(&self, serializer: S) -> std::result::Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        use serde::ser::SerializeStruct;
        let mut len = 0;
        if !self.module_id.is_empty() {
            len += 1;
        }
        if !self.manifest_id.is_empty() {
            len += 1;
        }
        let mut struct_ser = serializer.serialize_struct("command.CommandAddition", len)?;
        if !self.module_id.is_empty() {
            struct_ser.serialize_field("moduleId", &self.module_id)?;
        }
        if !self.manifest_id.is_empty() {
            struct_ser.serialize_field("manifestId", &self.manifest_id)?;
        }
        struct_ser.end()
    }
}
impl<'de> serde::Deserialize<'de> for CommandAddition {
    #[allow(deprecated)]
    fn deserialize<D>(deserializer: D) -> std::result::Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        const FIELDS: &[&str] = &[
            "module_id",
            "moduleId",
            "manifest_id",
            "manifestId",
        ];

        #[allow(clippy::enum_variant_names)]
        enum GeneratedField {
            ModuleId,
            ManifestId,
        }
        impl<'de> serde::Deserialize<'de> for GeneratedField {
            fn deserialize<D>(deserializer: D) -> std::result::Result<GeneratedField, D::Error>
            where
                D: serde::Deserializer<'de>,
            {
                struct GeneratedVisitor;

                impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
                    type Value = GeneratedField;

                    fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                        write!(formatter, "expected one of: {:?}", &FIELDS)
                    }

                    #[allow(unused_variables)]
                    fn visit_str<E>(self, value: &str) -> std::result::Result<GeneratedField, E>
                    where
                        E: serde::de::Error,
                    {
                        match value {
                            "moduleId" | "module_id" => Ok(GeneratedField::ModuleId),
                            "manifestId" | "manifest_id" => Ok(GeneratedField::ManifestId),
                            _ => Err(serde::de::Error::unknown_field(value, FIELDS)),
                        }
                    }
                }
                deserializer.deserialize_identifier(GeneratedVisitor)
            }
        }
        struct GeneratedVisitor;
        impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
            type Value = CommandAddition;

            fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                formatter.write_str("struct command.CommandAddition")
            }

            fn visit_map<V>(self, mut map_: V) -> std::result::Result<CommandAddition, V::Error>
                where
                    V: serde::de::MapAccess<'de>,
            {
                let mut module_id__ = None;
                let mut manifest_id__ = None;
                while let Some(k) = map_.next_key()? {
                    match k {
                        GeneratedField::ModuleId => {
                            if module_id__.is_some() {
                                return Err(serde::de::Error::duplicate_field("moduleId"));
                            }
                            module_id__ = Some(map_.next_value()?);
                        }
                        GeneratedField::ManifestId => {
                            if manifest_id__.is_some() {
                                return Err(serde::de::Error::duplicate_field("manifestId"));
                            }
                            manifest_id__ = Some(map_.next_value()?);
                        }
                    }
                }
                Ok(CommandAddition {
                    module_id: module_id__.unwrap_or_default(),
                    manifest_id: manifest_id__.unwrap_or_default(),
                })
            }
        }
        deserializer.deserialize_struct("command.CommandAddition", FIELDS, GeneratedVisitor)
    }
}
impl serde::Serialize for CommandDecision {
    #[allow(deprecated)]
    fn serialize<S>(&self, serializer: S) -> std::result::Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        use serde::ser::SerializeStruct;
        let mut len = 0;
        if !self.command_id.is_empty() {
            len += 1;
        }
        if !self.command.is_empty() {
            len += 1;
        }
        if self.action != 0 {
            len += 1;
        }
        if !self.manifest_id.is_empty() {
            len += 1;
        }
        if !self.actions_json.is_empty() {
            len += 1;
        }
        let mut struct_ser = serializer.serialize_struct("command.CommandDecision", len)?;
        if !self.command_id.is_empty() {
            struct_ser.serialize_field("commandId", &self.command_id)?;
        }
        if !self.command.is_empty() {
            struct_ser.serialize_field("command", &self.command)?;
        }
        if self.action != 0 {
            let v = CommandDecisionAction::try_from(self.action)
                .map_err(|_| serde::ser::Error::custom(format!("Invalid variant {}", self.action)))?;
            struct_ser.serialize_field("action", &v)?;
        }
        if !self.manifest_id.is_empty() {
            struct_ser.serialize_field("manifestId", &self.manifest_id)?;
        }
        if !self.actions_json.is_empty() {
            struct_ser.serialize_field("actionsJson", &self.actions_json)?;
        }
        struct_ser.end()
    }
}
impl<'de> serde::Deserialize<'de> for CommandDecision {
    #[allow(deprecated)]
    fn deserialize<D>(deserializer: D) -> std::result::Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        const FIELDS: &[&str] = &[
            "command_id",
            "commandId",
            "command",
            "action",
            "manifest_id",
            "manifestId",
            "actions_json",
            "actionsJson",
        ];

        #[allow(clippy::enum_variant_names)]
        enum GeneratedField {
            CommandId,
            Command,
            Action,
            ManifestId,
            ActionsJson,
        }
        impl<'de> serde::Deserialize<'de> for GeneratedField {
            fn deserialize<D>(deserializer: D) -> std::result::Result<GeneratedField, D::Error>
            where
                D: serde::Deserializer<'de>,
            {
                struct GeneratedVisitor;

                impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
                    type Value = GeneratedField;

                    fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                        write!(formatter, "expected one of: {:?}", &FIELDS)
                    }

                    #[allow(unused_variables)]
                    fn visit_str<E>(self, value: &str) -> std::result::Result<GeneratedField, E>
                    where
                        E: serde::de::Error,
                    {
                        match value {
                            "commandId" | "command_id" => Ok(GeneratedField::CommandId),
                            "command" => Ok(GeneratedField::Command),
                            "action" => Ok(GeneratedField::Action),
                            "manifestId" | "manifest_id" => Ok(GeneratedField::ManifestId),
                            "actionsJson" | "actions_json" => Ok(GeneratedField::ActionsJson),
                            _ => Err(serde::de::Error::unknown_field(value, FIELDS)),
                        }
                    }
                }
                deserializer.deserialize_identifier(GeneratedVisitor)
            }
        }
        struct GeneratedVisitor;
        impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
            type Value = CommandDecision;

            fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                formatter.write_str("struct command.CommandDecision")
            }

            fn visit_map<V>(self, mut map_: V) -> std::result::Result<CommandDecision, V::Error>
                where
                    V: serde::de::MapAccess<'de>,
            {
                let mut command_id__ = None;
                let mut command__ = None;
                let mut action__ = None;
                let mut manifest_id__ = None;
                let mut actions_json__ = None;
                while let Some(k) = map_.next_key()? {
                    match k {
                        GeneratedField::CommandId => {
                            if command_id__.is_some() {
                                return Err(serde::de::Error::duplicate_field("commandId"));
                            }
                            command_id__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Command => {
                            if command__.is_some() {
                                return Err(serde::de::Error::duplicate_field("command"));
                            }
                            command__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Action => {
                            if action__.is_some() {
                                return Err(serde::de::Error::duplicate_field("action"));
                            }
                            action__ = Some(map_.next_value::<CommandDecisionAction>()? as i32);
                        }
                        GeneratedField::ManifestId => {
                            if manifest_id__.is_some() {
                                return Err(serde::de::Error::duplicate_field("manifestId"));
                            }
                            manifest_id__ = Some(map_.next_value()?);
                        }
                        GeneratedField::ActionsJson => {
                            if actions_json__.is_some() {
                                return Err(serde::de::Error::duplicate_field("actionsJson"));
                            }
                            actions_json__ = Some(map_.next_value()?);
                        }
                    }
                }
                Ok(CommandDecision {
                    command_id: command_id__.unwrap_or_default(),
                    command: command__.unwrap_or_default(),
                    action: action__.unwrap_or_default(),
                    manifest_id: manifest_id__.unwrap_or_default(),
                    actions_json: actions_json__.unwrap_or_default(),
                })
            }
        }
        deserializer.deserialize_struct("command.CommandDecision", FIELDS, GeneratedVisitor)
    }
}
impl serde::Serialize for CommandDecisionAction {
    #[allow(deprecated)]
    fn serialize<S>(&self, serializer: S) -> std::result::Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        let variant = match self {
            Self::Unspecified => "COMMAND_DECISION_ACTION_UNSPECIFIED",
            Self::Overwrite => "COMMAND_DECISION_ACTION_OVERWRITE",
            Self::Append => "COMMAND_DECISION_ACTION_APPEND",
        };
        serializer.serialize_str(variant)
    }
}
impl<'de> serde::Deserialize<'de> for CommandDecisionAction {
    #[allow(deprecated)]
    fn deserialize<D>(deserializer: D) -> std::result::Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        const FIELDS: &[&str] = &[
            "COMMAND_DECISION_ACTION_UNSPECIFIED",
            "COMMAND_DECISION_ACTION_OVERWRITE",
            "COMMAND_DECISION_ACTION_APPEND",
        ];

        struct GeneratedVisitor;

        impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
            type Value = CommandDecisionAction;

            fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                write!(formatter, "expected one of: {:?}", &FIELDS)
            }

            fn visit_i64<E>(self, v: i64) -> std::result::Result<Self::Value, E>
            where
                E: serde::de::Error,
            {
                i32::try_from(v)
                    .ok()
                    .and_then(|x| x.try_into().ok())
                    .ok_or_else(|| {
                        serde::de::Error::invalid_value(serde::de::Unexpected::Signed(v), &self)
                    })
            }

            fn visit_u64<E>(self, v: u64) -> std::result::Result<Self::Value, E>
            where
                E: serde::de::Error,
            {
                i32::try_from(v)
                    .ok()
                    .and_then(|x| x.try_into().ok())
                    .ok_or_else(|| {
                        serde::de::Error::invalid_value(serde::de::Unexpected::Unsigned(v), &self)
                    })
            }

            fn visit_str<E>(self, value: &str) -> std::result::Result<Self::Value, E>
            where
                E: serde::de::Error,
            {
                match value {
                    "COMMAND_DECISION_ACTION_UNSPECIFIED" => Ok(CommandDecisionAction::Unspecified),
                    "COMMAND_DECISION_ACTION_OVERWRITE" => Ok(CommandDecisionAction::Overwrite),
                    "COMMAND_DECISION_ACTION_APPEND" => Ok(CommandDecisionAction::Append),
                    _ => Err(serde::de::Error::unknown_variant(value, FIELDS)),
                }
            }
        }
        deserializer.deserialize_any(GeneratedVisitor)
    }
}
impl serde::Serialize for CommandResponse {
    #[allow(deprecated)]
    fn serialize<S>(&self, serializer: S) -> std::result::Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        use serde::ser::SerializeStruct;
        let mut len = 0;
        if self.status.is_some() {
            len += 1;
        }
        if self.command.is_some() {
            len += 1;
        }
        let mut struct_ser = serializer.serialize_struct("command.CommandResponse", len)?;
        if let Some(v) = self.status.as_ref() {
            struct_ser.serialize_field("status", v)?;
        }
        if let Some(v) = self.command.as_ref() {
            struct_ser.serialize_field("command", v)?;
        }
        struct_ser.end()
    }
}
impl<'de> serde::Deserialize<'de> for CommandResponse {
    #[allow(deprecated)]
    fn deserialize<D>(deserializer: D) -> std::result::Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        const FIELDS: &[&str] = &[
            "status",
            "command",
        ];

        #[allow(clippy::enum_variant_names)]
        enum GeneratedField {
            Status,
            Command,
        }
        impl<'de> serde::Deserialize<'de> for GeneratedField {
            fn deserialize<D>(deserializer: D) -> std::result::Result<GeneratedField, D::Error>
            where
                D: serde::Deserializer<'de>,
            {
                struct GeneratedVisitor;

                impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
                    type Value = GeneratedField;

                    fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                        write!(formatter, "expected one of: {:?}", &FIELDS)
                    }

                    #[allow(unused_variables)]
                    fn visit_str<E>(self, value: &str) -> std::result::Result<GeneratedField, E>
                    where
                        E: serde::de::Error,
                    {
                        match value {
                            "status" => Ok(GeneratedField::Status),
                            "command" => Ok(GeneratedField::Command),
                            _ => Err(serde::de::Error::unknown_field(value, FIELDS)),
                        }
                    }
                }
                deserializer.deserialize_identifier(GeneratedVisitor)
            }
        }
        struct GeneratedVisitor;
        impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
            type Value = CommandResponse;

            fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                formatter.write_str("struct command.CommandResponse")
            }

            fn visit_map<V>(self, mut map_: V) -> std::result::Result<CommandResponse, V::Error>
                where
                    V: serde::de::MapAccess<'de>,
            {
                let mut status__ = None;
                let mut command__ = None;
                while let Some(k) = map_.next_key()? {
                    match k {
                        GeneratedField::Status => {
                            if status__.is_some() {
                                return Err(serde::de::Error::duplicate_field("status"));
                            }
                            status__ = map_.next_value()?;
                        }
                        GeneratedField::Command => {
                            if command__.is_some() {
                                return Err(serde::de::Error::duplicate_field("command"));
                            }
                            command__ = map_.next_value()?;
                        }
                    }
                }
                Ok(CommandResponse {
                    status: status__,
                    command: command__,
                })
            }
        }
        deserializer.deserialize_struct("command.CommandResponse", FIELDS, GeneratedVisitor)
    }
}
impl serde::Serialize for CreateCommandRequest {
    #[allow(deprecated)]
    fn serialize<S>(&self, serializer: S) -> std::result::Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        use serde::ser::SerializeStruct;
        let mut len = 0;
        if !self.command.is_empty() {
            len += 1;
        }
        if self.enabled {
            len += 1;
        }
        if self.cooldown != 0 {
            len += 1;
        }
        if self.priority != 0 {
            len += 1;
        }
        if !self.created_by_type.is_empty() {
            len += 1;
        }
        if !self.created_by_ref.is_empty() {
            len += 1;
        }
        if !self.visibility.is_empty() {
            len += 1;
        }
        if !self.group_ids.is_empty() {
            len += 1;
        }
        if !self.usernames.is_empty() {
            len += 1;
        }
        if !self.argument_pattern.is_empty() {
            len += 1;
        }
        if !self.actions_json.is_empty() {
            len += 1;
        }
        if !self.steps_json.is_empty() {
            len += 1;
        }
        if !self.manifest_id.is_empty() {
            len += 1;
        }
        if self.record_only {
            len += 1;
        }
        let mut struct_ser = serializer.serialize_struct("command.CreateCommandRequest", len)?;
        if !self.command.is_empty() {
            struct_ser.serialize_field("command", &self.command)?;
        }
        if self.enabled {
            struct_ser.serialize_field("enabled", &self.enabled)?;
        }
        if self.cooldown != 0 {
            struct_ser.serialize_field("cooldown", &self.cooldown)?;
        }
        if self.priority != 0 {
            struct_ser.serialize_field("priority", &self.priority)?;
        }
        if !self.created_by_type.is_empty() {
            struct_ser.serialize_field("createdByType", &self.created_by_type)?;
        }
        if !self.created_by_ref.is_empty() {
            struct_ser.serialize_field("createdByRef", &self.created_by_ref)?;
        }
        if !self.visibility.is_empty() {
            struct_ser.serialize_field("visibility", &self.visibility)?;
        }
        if !self.group_ids.is_empty() {
            struct_ser.serialize_field("groupIds", &self.group_ids)?;
        }
        if !self.usernames.is_empty() {
            struct_ser.serialize_field("usernames", &self.usernames)?;
        }
        if !self.argument_pattern.is_empty() {
            struct_ser.serialize_field("argumentPattern", &self.argument_pattern)?;
        }
        if !self.actions_json.is_empty() {
            struct_ser.serialize_field("actionsJson", &self.actions_json)?;
        }
        if !self.steps_json.is_empty() {
            struct_ser.serialize_field("stepsJson", &self.steps_json)?;
        }
        if !self.manifest_id.is_empty() {
            struct_ser.serialize_field("manifestId", &self.manifest_id)?;
        }
        if self.record_only {
            struct_ser.serialize_field("recordOnly", &self.record_only)?;
        }
        struct_ser.end()
    }
}
impl<'de> serde::Deserialize<'de> for CreateCommandRequest {
    #[allow(deprecated)]
    fn deserialize<D>(deserializer: D) -> std::result::Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        const FIELDS: &[&str] = &[
            "command",
            "enabled",
            "cooldown",
            "priority",
            "created_by_type",
            "createdByType",
            "created_by_ref",
            "createdByRef",
            "visibility",
            "group_ids",
            "groupIds",
            "usernames",
            "argument_pattern",
            "argumentPattern",
            "actions_json",
            "actionsJson",
            "steps_json",
            "stepsJson",
            "manifest_id",
            "manifestId",
            "record_only",
            "recordOnly",
        ];

        #[allow(clippy::enum_variant_names)]
        enum GeneratedField {
            Command,
            Enabled,
            Cooldown,
            Priority,
            CreatedByType,
            CreatedByRef,
            Visibility,
            GroupIds,
            Usernames,
            ArgumentPattern,
            ActionsJson,
            StepsJson,
            ManifestId,
            RecordOnly,
        }
        impl<'de> serde::Deserialize<'de> for GeneratedField {
            fn deserialize<D>(deserializer: D) -> std::result::Result<GeneratedField, D::Error>
            where
                D: serde::Deserializer<'de>,
            {
                struct GeneratedVisitor;

                impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
                    type Value = GeneratedField;

                    fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                        write!(formatter, "expected one of: {:?}", &FIELDS)
                    }

                    #[allow(unused_variables)]
                    fn visit_str<E>(self, value: &str) -> std::result::Result<GeneratedField, E>
                    where
                        E: serde::de::Error,
                    {
                        match value {
                            "command" => Ok(GeneratedField::Command),
                            "enabled" => Ok(GeneratedField::Enabled),
                            "cooldown" => Ok(GeneratedField::Cooldown),
                            "priority" => Ok(GeneratedField::Priority),
                            "createdByType" | "created_by_type" => Ok(GeneratedField::CreatedByType),
                            "createdByRef" | "created_by_ref" => Ok(GeneratedField::CreatedByRef),
                            "visibility" => Ok(GeneratedField::Visibility),
                            "groupIds" | "group_ids" => Ok(GeneratedField::GroupIds),
                            "usernames" => Ok(GeneratedField::Usernames),
                            "argumentPattern" | "argument_pattern" => Ok(GeneratedField::ArgumentPattern),
                            "actionsJson" | "actions_json" => Ok(GeneratedField::ActionsJson),
                            "stepsJson" | "steps_json" => Ok(GeneratedField::StepsJson),
                            "manifestId" | "manifest_id" => Ok(GeneratedField::ManifestId),
                            "recordOnly" | "record_only" => Ok(GeneratedField::RecordOnly),
                            _ => Err(serde::de::Error::unknown_field(value, FIELDS)),
                        }
                    }
                }
                deserializer.deserialize_identifier(GeneratedVisitor)
            }
        }
        struct GeneratedVisitor;
        impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
            type Value = CreateCommandRequest;

            fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                formatter.write_str("struct command.CreateCommandRequest")
            }

            fn visit_map<V>(self, mut map_: V) -> std::result::Result<CreateCommandRequest, V::Error>
                where
                    V: serde::de::MapAccess<'de>,
            {
                let mut command__ = None;
                let mut enabled__ = None;
                let mut cooldown__ = None;
                let mut priority__ = None;
                let mut created_by_type__ = None;
                let mut created_by_ref__ = None;
                let mut visibility__ = None;
                let mut group_ids__ = None;
                let mut usernames__ = None;
                let mut argument_pattern__ = None;
                let mut actions_json__ = None;
                let mut steps_json__ = None;
                let mut manifest_id__ = None;
                let mut record_only__ = None;
                while let Some(k) = map_.next_key()? {
                    match k {
                        GeneratedField::Command => {
                            if command__.is_some() {
                                return Err(serde::de::Error::duplicate_field("command"));
                            }
                            command__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Enabled => {
                            if enabled__.is_some() {
                                return Err(serde::de::Error::duplicate_field("enabled"));
                            }
                            enabled__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Cooldown => {
                            if cooldown__.is_some() {
                                return Err(serde::de::Error::duplicate_field("cooldown"));
                            }
                            cooldown__ = 
                                Some(map_.next_value::<::pbjson::private::NumberDeserialize<_>>()?.0)
                            ;
                        }
                        GeneratedField::Priority => {
                            if priority__.is_some() {
                                return Err(serde::de::Error::duplicate_field("priority"));
                            }
                            priority__ = 
                                Some(map_.next_value::<::pbjson::private::NumberDeserialize<_>>()?.0)
                            ;
                        }
                        GeneratedField::CreatedByType => {
                            if created_by_type__.is_some() {
                                return Err(serde::de::Error::duplicate_field("createdByType"));
                            }
                            created_by_type__ = Some(map_.next_value()?);
                        }
                        GeneratedField::CreatedByRef => {
                            if created_by_ref__.is_some() {
                                return Err(serde::de::Error::duplicate_field("createdByRef"));
                            }
                            created_by_ref__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Visibility => {
                            if visibility__.is_some() {
                                return Err(serde::de::Error::duplicate_field("visibility"));
                            }
                            visibility__ = Some(map_.next_value()?);
                        }
                        GeneratedField::GroupIds => {
                            if group_ids__.is_some() {
                                return Err(serde::de::Error::duplicate_field("groupIds"));
                            }
                            group_ids__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Usernames => {
                            if usernames__.is_some() {
                                return Err(serde::de::Error::duplicate_field("usernames"));
                            }
                            usernames__ = Some(map_.next_value()?);
                        }
                        GeneratedField::ArgumentPattern => {
                            if argument_pattern__.is_some() {
                                return Err(serde::de::Error::duplicate_field("argumentPattern"));
                            }
                            argument_pattern__ = Some(map_.next_value()?);
                        }
                        GeneratedField::ActionsJson => {
                            if actions_json__.is_some() {
                                return Err(serde::de::Error::duplicate_field("actionsJson"));
                            }
                            actions_json__ = Some(map_.next_value()?);
                        }
                        GeneratedField::StepsJson => {
                            if steps_json__.is_some() {
                                return Err(serde::de::Error::duplicate_field("stepsJson"));
                            }
                            steps_json__ = Some(map_.next_value()?);
                        }
                        GeneratedField::ManifestId => {
                            if manifest_id__.is_some() {
                                return Err(serde::de::Error::duplicate_field("manifestId"));
                            }
                            manifest_id__ = Some(map_.next_value()?);
                        }
                        GeneratedField::RecordOnly => {
                            if record_only__.is_some() {
                                return Err(serde::de::Error::duplicate_field("recordOnly"));
                            }
                            record_only__ = Some(map_.next_value()?);
                        }
                    }
                }
                Ok(CreateCommandRequest {
                    command: command__.unwrap_or_default(),
                    enabled: enabled__.unwrap_or_default(),
                    cooldown: cooldown__.unwrap_or_default(),
                    priority: priority__.unwrap_or_default(),
                    created_by_type: created_by_type__.unwrap_or_default(),
                    created_by_ref: created_by_ref__.unwrap_or_default(),
                    visibility: visibility__.unwrap_or_default(),
                    group_ids: group_ids__.unwrap_or_default(),
                    usernames: usernames__.unwrap_or_default(),
                    argument_pattern: argument_pattern__.unwrap_or_default(),
                    actions_json: actions_json__.unwrap_or_default(),
                    steps_json: steps_json__.unwrap_or_default(),
                    manifest_id: manifest_id__.unwrap_or_default(),
                    record_only: record_only__.unwrap_or_default(),
                })
            }
        }
        deserializer.deserialize_struct("command.CreateCommandRequest", FIELDS, GeneratedVisitor)
    }
}
impl serde::Serialize for DeleteCommandRequest {
    #[allow(deprecated)]
    fn serialize<S>(&self, serializer: S) -> std::result::Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        use serde::ser::SerializeStruct;
        let mut len = 0;
        if !self.id.is_empty() {
            len += 1;
        }
        let mut struct_ser = serializer.serialize_struct("command.DeleteCommandRequest", len)?;
        if !self.id.is_empty() {
            struct_ser.serialize_field("id", &self.id)?;
        }
        struct_ser.end()
    }
}
impl<'de> serde::Deserialize<'de> for DeleteCommandRequest {
    #[allow(deprecated)]
    fn deserialize<D>(deserializer: D) -> std::result::Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        const FIELDS: &[&str] = &[
            "id",
        ];

        #[allow(clippy::enum_variant_names)]
        enum GeneratedField {
            Id,
        }
        impl<'de> serde::Deserialize<'de> for GeneratedField {
            fn deserialize<D>(deserializer: D) -> std::result::Result<GeneratedField, D::Error>
            where
                D: serde::Deserializer<'de>,
            {
                struct GeneratedVisitor;

                impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
                    type Value = GeneratedField;

                    fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                        write!(formatter, "expected one of: {:?}", &FIELDS)
                    }

                    #[allow(unused_variables)]
                    fn visit_str<E>(self, value: &str) -> std::result::Result<GeneratedField, E>
                    where
                        E: serde::de::Error,
                    {
                        match value {
                            "id" => Ok(GeneratedField::Id),
                            _ => Err(serde::de::Error::unknown_field(value, FIELDS)),
                        }
                    }
                }
                deserializer.deserialize_identifier(GeneratedVisitor)
            }
        }
        struct GeneratedVisitor;
        impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
            type Value = DeleteCommandRequest;

            fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                formatter.write_str("struct command.DeleteCommandRequest")
            }

            fn visit_map<V>(self, mut map_: V) -> std::result::Result<DeleteCommandRequest, V::Error>
                where
                    V: serde::de::MapAccess<'de>,
            {
                let mut id__ = None;
                while let Some(k) = map_.next_key()? {
                    match k {
                        GeneratedField::Id => {
                            if id__.is_some() {
                                return Err(serde::de::Error::duplicate_field("id"));
                            }
                            id__ = Some(map_.next_value()?);
                        }
                    }
                }
                Ok(DeleteCommandRequest {
                    id: id__.unwrap_or_default(),
                })
            }
        }
        deserializer.deserialize_struct("command.DeleteCommandRequest", FIELDS, GeneratedVisitor)
    }
}
impl serde::Serialize for GetCommandRequest {
    #[allow(deprecated)]
    fn serialize<S>(&self, serializer: S) -> std::result::Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        use serde::ser::SerializeStruct;
        let mut len = 0;
        if !self.command.is_empty() {
            len += 1;
        }
        if self.username.is_some() {
            len += 1;
        }
        let mut struct_ser = serializer.serialize_struct("command.GetCommandRequest", len)?;
        if !self.command.is_empty() {
            struct_ser.serialize_field("command", &self.command)?;
        }
        if let Some(v) = self.username.as_ref() {
            struct_ser.serialize_field("username", v)?;
        }
        struct_ser.end()
    }
}
impl<'de> serde::Deserialize<'de> for GetCommandRequest {
    #[allow(deprecated)]
    fn deserialize<D>(deserializer: D) -> std::result::Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        const FIELDS: &[&str] = &[
            "command",
            "username",
        ];

        #[allow(clippy::enum_variant_names)]
        enum GeneratedField {
            Command,
            Username,
        }
        impl<'de> serde::Deserialize<'de> for GeneratedField {
            fn deserialize<D>(deserializer: D) -> std::result::Result<GeneratedField, D::Error>
            where
                D: serde::Deserializer<'de>,
            {
                struct GeneratedVisitor;

                impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
                    type Value = GeneratedField;

                    fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                        write!(formatter, "expected one of: {:?}", &FIELDS)
                    }

                    #[allow(unused_variables)]
                    fn visit_str<E>(self, value: &str) -> std::result::Result<GeneratedField, E>
                    where
                        E: serde::de::Error,
                    {
                        match value {
                            "command" => Ok(GeneratedField::Command),
                            "username" => Ok(GeneratedField::Username),
                            _ => Err(serde::de::Error::unknown_field(value, FIELDS)),
                        }
                    }
                }
                deserializer.deserialize_identifier(GeneratedVisitor)
            }
        }
        struct GeneratedVisitor;
        impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
            type Value = GetCommandRequest;

            fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                formatter.write_str("struct command.GetCommandRequest")
            }

            fn visit_map<V>(self, mut map_: V) -> std::result::Result<GetCommandRequest, V::Error>
                where
                    V: serde::de::MapAccess<'de>,
            {
                let mut command__ = None;
                let mut username__ = None;
                while let Some(k) = map_.next_key()? {
                    match k {
                        GeneratedField::Command => {
                            if command__.is_some() {
                                return Err(serde::de::Error::duplicate_field("command"));
                            }
                            command__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Username => {
                            if username__.is_some() {
                                return Err(serde::de::Error::duplicate_field("username"));
                            }
                            username__ = map_.next_value()?;
                        }
                    }
                }
                Ok(GetCommandRequest {
                    command: command__.unwrap_or_default(),
                    username: username__,
                })
            }
        }
        deserializer.deserialize_struct("command.GetCommandRequest", FIELDS, GeneratedVisitor)
    }
}
impl serde::Serialize for ListCommandsRequest {
    #[allow(deprecated)]
    fn serialize<S>(&self, serializer: S) -> std::result::Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        use serde::ser::SerializeStruct;
        let mut len = 0;
        if self.include_disabled {
            len += 1;
        }
        let mut struct_ser = serializer.serialize_struct("command.ListCommandsRequest", len)?;
        if self.include_disabled {
            struct_ser.serialize_field("includeDisabled", &self.include_disabled)?;
        }
        struct_ser.end()
    }
}
impl<'de> serde::Deserialize<'de> for ListCommandsRequest {
    #[allow(deprecated)]
    fn deserialize<D>(deserializer: D) -> std::result::Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        const FIELDS: &[&str] = &[
            "include_disabled",
            "includeDisabled",
        ];

        #[allow(clippy::enum_variant_names)]
        enum GeneratedField {
            IncludeDisabled,
        }
        impl<'de> serde::Deserialize<'de> for GeneratedField {
            fn deserialize<D>(deserializer: D) -> std::result::Result<GeneratedField, D::Error>
            where
                D: serde::Deserializer<'de>,
            {
                struct GeneratedVisitor;

                impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
                    type Value = GeneratedField;

                    fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                        write!(formatter, "expected one of: {:?}", &FIELDS)
                    }

                    #[allow(unused_variables)]
                    fn visit_str<E>(self, value: &str) -> std::result::Result<GeneratedField, E>
                    where
                        E: serde::de::Error,
                    {
                        match value {
                            "includeDisabled" | "include_disabled" => Ok(GeneratedField::IncludeDisabled),
                            _ => Err(serde::de::Error::unknown_field(value, FIELDS)),
                        }
                    }
                }
                deserializer.deserialize_identifier(GeneratedVisitor)
            }
        }
        struct GeneratedVisitor;
        impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
            type Value = ListCommandsRequest;

            fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                formatter.write_str("struct command.ListCommandsRequest")
            }

            fn visit_map<V>(self, mut map_: V) -> std::result::Result<ListCommandsRequest, V::Error>
                where
                    V: serde::de::MapAccess<'de>,
            {
                let mut include_disabled__ = None;
                while let Some(k) = map_.next_key()? {
                    match k {
                        GeneratedField::IncludeDisabled => {
                            if include_disabled__.is_some() {
                                return Err(serde::de::Error::duplicate_field("includeDisabled"));
                            }
                            include_disabled__ = Some(map_.next_value()?);
                        }
                    }
                }
                Ok(ListCommandsRequest {
                    include_disabled: include_disabled__.unwrap_or_default(),
                })
            }
        }
        deserializer.deserialize_struct("command.ListCommandsRequest", FIELDS, GeneratedVisitor)
    }
}
impl serde::Serialize for ListCommandsResponse {
    #[allow(deprecated)]
    fn serialize<S>(&self, serializer: S) -> std::result::Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        use serde::ser::SerializeStruct;
        let mut len = 0;
        if self.status.is_some() {
            len += 1;
        }
        if !self.commands.is_empty() {
            len += 1;
        }
        let mut struct_ser = serializer.serialize_struct("command.ListCommandsResponse", len)?;
        if let Some(v) = self.status.as_ref() {
            struct_ser.serialize_field("status", v)?;
        }
        if !self.commands.is_empty() {
            struct_ser.serialize_field("commands", &self.commands)?;
        }
        struct_ser.end()
    }
}
impl<'de> serde::Deserialize<'de> for ListCommandsResponse {
    #[allow(deprecated)]
    fn deserialize<D>(deserializer: D) -> std::result::Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        const FIELDS: &[&str] = &[
            "status",
            "commands",
        ];

        #[allow(clippy::enum_variant_names)]
        enum GeneratedField {
            Status,
            Commands,
        }
        impl<'de> serde::Deserialize<'de> for GeneratedField {
            fn deserialize<D>(deserializer: D) -> std::result::Result<GeneratedField, D::Error>
            where
                D: serde::Deserializer<'de>,
            {
                struct GeneratedVisitor;

                impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
                    type Value = GeneratedField;

                    fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                        write!(formatter, "expected one of: {:?}", &FIELDS)
                    }

                    #[allow(unused_variables)]
                    fn visit_str<E>(self, value: &str) -> std::result::Result<GeneratedField, E>
                    where
                        E: serde::de::Error,
                    {
                        match value {
                            "status" => Ok(GeneratedField::Status),
                            "commands" => Ok(GeneratedField::Commands),
                            _ => Err(serde::de::Error::unknown_field(value, FIELDS)),
                        }
                    }
                }
                deserializer.deserialize_identifier(GeneratedVisitor)
            }
        }
        struct GeneratedVisitor;
        impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
            type Value = ListCommandsResponse;

            fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                formatter.write_str("struct command.ListCommandsResponse")
            }

            fn visit_map<V>(self, mut map_: V) -> std::result::Result<ListCommandsResponse, V::Error>
                where
                    V: serde::de::MapAccess<'de>,
            {
                let mut status__ = None;
                let mut commands__ = None;
                while let Some(k) = map_.next_key()? {
                    match k {
                        GeneratedField::Status => {
                            if status__.is_some() {
                                return Err(serde::de::Error::duplicate_field("status"));
                            }
                            status__ = map_.next_value()?;
                        }
                        GeneratedField::Commands => {
                            if commands__.is_some() {
                                return Err(serde::de::Error::duplicate_field("commands"));
                            }
                            commands__ = Some(map_.next_value()?);
                        }
                    }
                }
                Ok(ListCommandsResponse {
                    status: status__,
                    commands: commands__.unwrap_or_default(),
                })
            }
        }
        deserializer.deserialize_struct("command.ListCommandsResponse", FIELDS, GeneratedVisitor)
    }
}
impl serde::Serialize for UpdateCommandRequest {
    #[allow(deprecated)]
    fn serialize<S>(&self, serializer: S) -> std::result::Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        use serde::ser::SerializeStruct;
        let mut len = 0;
        if !self.id.is_empty() {
            len += 1;
        }
        if !self.command.is_empty() {
            len += 1;
        }
        if self.enabled {
            len += 1;
        }
        if self.cooldown != 0 {
            len += 1;
        }
        if self.priority != 0 {
            len += 1;
        }
        if !self.visibility.is_empty() {
            len += 1;
        }
        if !self.group_ids.is_empty() {
            len += 1;
        }
        if !self.usernames.is_empty() {
            len += 1;
        }
        if !self.argument_pattern.is_empty() {
            len += 1;
        }
        if !self.actions_json.is_empty() {
            len += 1;
        }
        if self.steps_json.is_some() {
            len += 1;
        }
        let mut struct_ser = serializer.serialize_struct("command.UpdateCommandRequest", len)?;
        if !self.id.is_empty() {
            struct_ser.serialize_field("id", &self.id)?;
        }
        if !self.command.is_empty() {
            struct_ser.serialize_field("command", &self.command)?;
        }
        if self.enabled {
            struct_ser.serialize_field("enabled", &self.enabled)?;
        }
        if self.cooldown != 0 {
            struct_ser.serialize_field("cooldown", &self.cooldown)?;
        }
        if self.priority != 0 {
            struct_ser.serialize_field("priority", &self.priority)?;
        }
        if !self.visibility.is_empty() {
            struct_ser.serialize_field("visibility", &self.visibility)?;
        }
        if !self.group_ids.is_empty() {
            struct_ser.serialize_field("groupIds", &self.group_ids)?;
        }
        if !self.usernames.is_empty() {
            struct_ser.serialize_field("usernames", &self.usernames)?;
        }
        if !self.argument_pattern.is_empty() {
            struct_ser.serialize_field("argumentPattern", &self.argument_pattern)?;
        }
        if !self.actions_json.is_empty() {
            struct_ser.serialize_field("actionsJson", &self.actions_json)?;
        }
        if let Some(v) = self.steps_json.as_ref() {
            struct_ser.serialize_field("stepsJson", v)?;
        }
        struct_ser.end()
    }
}
impl<'de> serde::Deserialize<'de> for UpdateCommandRequest {
    #[allow(deprecated)]
    fn deserialize<D>(deserializer: D) -> std::result::Result<Self, D::Error>
    where
        D: serde::Deserializer<'de>,
    {
        const FIELDS: &[&str] = &[
            "id",
            "command",
            "enabled",
            "cooldown",
            "priority",
            "visibility",
            "group_ids",
            "groupIds",
            "usernames",
            "argument_pattern",
            "argumentPattern",
            "actions_json",
            "actionsJson",
            "steps_json",
            "stepsJson",
        ];

        #[allow(clippy::enum_variant_names)]
        enum GeneratedField {
            Id,
            Command,
            Enabled,
            Cooldown,
            Priority,
            Visibility,
            GroupIds,
            Usernames,
            ArgumentPattern,
            ActionsJson,
            StepsJson,
        }
        impl<'de> serde::Deserialize<'de> for GeneratedField {
            fn deserialize<D>(deserializer: D) -> std::result::Result<GeneratedField, D::Error>
            where
                D: serde::Deserializer<'de>,
            {
                struct GeneratedVisitor;

                impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
                    type Value = GeneratedField;

                    fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                        write!(formatter, "expected one of: {:?}", &FIELDS)
                    }

                    #[allow(unused_variables)]
                    fn visit_str<E>(self, value: &str) -> std::result::Result<GeneratedField, E>
                    where
                        E: serde::de::Error,
                    {
                        match value {
                            "id" => Ok(GeneratedField::Id),
                            "command" => Ok(GeneratedField::Command),
                            "enabled" => Ok(GeneratedField::Enabled),
                            "cooldown" => Ok(GeneratedField::Cooldown),
                            "priority" => Ok(GeneratedField::Priority),
                            "visibility" => Ok(GeneratedField::Visibility),
                            "groupIds" | "group_ids" => Ok(GeneratedField::GroupIds),
                            "usernames" => Ok(GeneratedField::Usernames),
                            "argumentPattern" | "argument_pattern" => Ok(GeneratedField::ArgumentPattern),
                            "actionsJson" | "actions_json" => Ok(GeneratedField::ActionsJson),
                            "stepsJson" | "steps_json" => Ok(GeneratedField::StepsJson),
                            _ => Err(serde::de::Error::unknown_field(value, FIELDS)),
                        }
                    }
                }
                deserializer.deserialize_identifier(GeneratedVisitor)
            }
        }
        struct GeneratedVisitor;
        impl<'de> serde::de::Visitor<'de> for GeneratedVisitor {
            type Value = UpdateCommandRequest;

            fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
                formatter.write_str("struct command.UpdateCommandRequest")
            }

            fn visit_map<V>(self, mut map_: V) -> std::result::Result<UpdateCommandRequest, V::Error>
                where
                    V: serde::de::MapAccess<'de>,
            {
                let mut id__ = None;
                let mut command__ = None;
                let mut enabled__ = None;
                let mut cooldown__ = None;
                let mut priority__ = None;
                let mut visibility__ = None;
                let mut group_ids__ = None;
                let mut usernames__ = None;
                let mut argument_pattern__ = None;
                let mut actions_json__ = None;
                let mut steps_json__ = None;
                while let Some(k) = map_.next_key()? {
                    match k {
                        GeneratedField::Id => {
                            if id__.is_some() {
                                return Err(serde::de::Error::duplicate_field("id"));
                            }
                            id__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Command => {
                            if command__.is_some() {
                                return Err(serde::de::Error::duplicate_field("command"));
                            }
                            command__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Enabled => {
                            if enabled__.is_some() {
                                return Err(serde::de::Error::duplicate_field("enabled"));
                            }
                            enabled__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Cooldown => {
                            if cooldown__.is_some() {
                                return Err(serde::de::Error::duplicate_field("cooldown"));
                            }
                            cooldown__ = 
                                Some(map_.next_value::<::pbjson::private::NumberDeserialize<_>>()?.0)
                            ;
                        }
                        GeneratedField::Priority => {
                            if priority__.is_some() {
                                return Err(serde::de::Error::duplicate_field("priority"));
                            }
                            priority__ = 
                                Some(map_.next_value::<::pbjson::private::NumberDeserialize<_>>()?.0)
                            ;
                        }
                        GeneratedField::Visibility => {
                            if visibility__.is_some() {
                                return Err(serde::de::Error::duplicate_field("visibility"));
                            }
                            visibility__ = Some(map_.next_value()?);
                        }
                        GeneratedField::GroupIds => {
                            if group_ids__.is_some() {
                                return Err(serde::de::Error::duplicate_field("groupIds"));
                            }
                            group_ids__ = Some(map_.next_value()?);
                        }
                        GeneratedField::Usernames => {
                            if usernames__.is_some() {
                                return Err(serde::de::Error::duplicate_field("usernames"));
                            }
                            usernames__ = Some(map_.next_value()?);
                        }
                        GeneratedField::ArgumentPattern => {
                            if argument_pattern__.is_some() {
                                return Err(serde::de::Error::duplicate_field("argumentPattern"));
                            }
                            argument_pattern__ = Some(map_.next_value()?);
                        }
                        GeneratedField::ActionsJson => {
                            if actions_json__.is_some() {
                                return Err(serde::de::Error::duplicate_field("actionsJson"));
                            }
                            actions_json__ = Some(map_.next_value()?);
                        }
                        GeneratedField::StepsJson => {
                            if steps_json__.is_some() {
                                return Err(serde::de::Error::duplicate_field("stepsJson"));
                            }
                            steps_json__ = map_.next_value()?;
                        }
                    }
                }
                Ok(UpdateCommandRequest {
                    id: id__.unwrap_or_default(),
                    command: command__.unwrap_or_default(),
                    enabled: enabled__.unwrap_or_default(),
                    cooldown: cooldown__.unwrap_or_default(),
                    priority: priority__.unwrap_or_default(),
                    visibility: visibility__.unwrap_or_default(),
                    group_ids: group_ids__.unwrap_or_default(),
                    usernames: usernames__.unwrap_or_default(),
                    argument_pattern: argument_pattern__.unwrap_or_default(),
                    actions_json: actions_json__.unwrap_or_default(),
                    steps_json: steps_json__,
                })
            }
        }
        deserializer.deserialize_struct("command.UpdateCommandRequest", FIELDS, GeneratedVisitor)
    }
}
