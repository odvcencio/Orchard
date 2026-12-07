package service

import (
	arbitergrammar "m31labs.dev/arbiter/grammar"
	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

const arbiterHighlightQuery = `;; Arbiter rule engine DSL highlights
;; Ordered from general fallbacks to specific semantic captures (later wins).

;; Base identifier fallback (must stay at top so specific rules below override it)
(identifier) @variable

;; Comments & literals
(comment) @comment
(string_literal) @string
(slack_channel_literal) @string.special
(resource_literal) @string.special
(timestamp_literal) @string.special
(number_literal) @number
(decimal_literal) @number
(quantity_literal) @number
(duration_literal) @number
(temporal_duration_literal) @number
(unit_literal) @type.builtin
(bool_literal) @constant.builtin
"null" @constant.builtin
(toggle_state) @constant.builtin

;; Punctuation
["," ":" "." "|"] @punctuation.delimiter
["{" "}" "(" ")" "[" "]"] @punctuation.bracket
(type_name "<" @punctuation.bracket ">" @punctuation.bracket)
(input_field_type "<" @punctuation.bracket ">" @punctuation.bracket)

;; Operators
(comparison_expr op: _ @operator)
(math_expr op: _ @operator)
(product_expr op: _ @operator)
"=" @operator
(schema_field_declaration optional: "?" @operator)
(input_field optional: "?" @operator)
(arbiter_wildcard) @operator

;; Logical & collection keyword operators
[
  "or"
  "and"
  "not"
  "in"
  "contains"
  "retains"
  "subset_of"
  "superset_of"
  "vague_contains"
  "starts_with"
  "ends_with"
  "matches"
  "between"
  "is"
] @keyword

;; Member access, calls & secrets
(member_expr field: (identifier) @property)
(call_expr function: (identifier) @function)
(secret_ref "secret" @function.builtin)

;; Built-in types
(parameterized_number_type) @type.builtin
(parameterized_decimal_type) @type.builtin
[
  "number"
  "decimal"
  "string"
  "bool"
  "boolean"
  "timestamp"
  "list"
] @type.builtin

;; Includes, imports & tags
(include_declaration "include" @keyword)
(include_declaration path: (string_literal) @string.special.path)

(import_declaration "import" @keyword)
(import_declaration "as" @keyword)
(import_declaration path: (string_literal) @string.special.path)
(import_declaration alias: (identifier) @namespace)

(tag_declaration ["tag" "tags"] @keyword)
(tag_declaration value: (string_literal) @attribute)
(tag_clause ["tag" "tags"] @keyword)
(tag_clause value: (string_literal) @attribute)

;; Schemas: feature, fact, outcome, input, table
(feature_declaration "feature" @keyword)
(feature_declaration name: (identifier) @type.definition)
(feature_declaration "from" @keyword)
(field_declaration name: (identifier) @property)

(fact_declaration "fact" @keyword)
(fact_declaration name: (identifier) @type.definition)

(outcome_declaration "outcome" @keyword)
(outcome_declaration name: (identifier) @type.definition)

(schema_field_declaration name: (identifier) @property)

(input_declaration "input" @keyword)
(input_declaration "from" @keyword)
(input_declaration "proto" @keyword)
(input_declaration "message" @keyword)
(input_declaration "go" @keyword)
(input_declaration "type" @keyword)
(input_field name: (identifier) @property)

(table_declaration "table" @keyword)
(table_declaration name: (identifier) @type.definition)
(table_column_header name: (identifier) @property)

;; Constants & templates
(const_declaration "const" @keyword)
(const_declaration name: (identifier) @constant)

(template_declaration "template" @keyword)
(template_declaration name: (identifier) @function)
(template_declaration param: (identifier) @variable.parameter)

;; Strategies
(strategy_declaration "strategy" @keyword)
(strategy_declaration name: (identifier) @function)
(strategy_declaration "returns" @keyword)
(strategy_declaration returns: (identifier) @type)
(strategy_when_candidate "then" @keyword)
(strategy_when_candidate action_name: (identifier) @function)
(strategy_else_candidate "else" @keyword)
(strategy_else_candidate action_name: (identifier) @function)

;; Workers
(worker_declaration "worker" @keyword)
(worker_declaration name: (identifier) @type.definition)
(worker_input_clause "input" @keyword)
(worker_input_clause schema: (identifier) @type)
(worker_input_clause input: (identifier) @type)
(worker_output_clause "output" @keyword)
(worker_output_clause schema: (identifier) @type)
(worker_output_clause output: (identifier) @type)
(worker_runtime_clause (worker_handler_kind) @keyword)

;; Arbiters
(arbiter_declaration "arbiter" @keyword)
(arbiter_declaration name: (identifier) @type.definition)
(arbiter_poll_clause "poll" @keyword)
(arbiter_stream_clause "stream" @keyword)
(arbiter_schedule_clause "schedule" @keyword)
(arbiter_schedule_clause "source" @keyword)
(arbiter_source_clause "source" @keyword)
(arbiter_checkpoint_clause "checkpoint" @keyword)
(arbiter_handler_clause "on" @keyword)
(arbiter_handler_clause outcome: (identifier) @type)
(arbiter_handler_filter "where" @keyword)
(arbiter_handler_kind) @keyword

;; Segments
(segment_declaration "segment" @keyword)
(segment_declaration name: (identifier) @type.definition)

;; Rules & expert rules
(rule_declaration "rule" @keyword)
(rule_declaration name: (identifier) @function)
(rule_declaration "priority" @keyword)
(rule_priority "priority" @keyword)

(expert_rule_declaration "expert" @keyword)
(expert_rule_declaration "rule" @keyword)
(expert_rule_declaration name: (identifier) @function)
(expert_rule_declaration "priority" @keyword)
(expert_rule_priority "priority" @keyword)
(expert_rule_cooldown "cooldown" @keyword)
(expert_rule_debounce "debounce" @keyword)

;; Governance clauses
(kill_switch "kill_switch" @keyword)
(kill_switch) @keyword
(no_loop) @keyword
(stable) @keyword
(per_fact) @keyword
(rule_requires "requires" @keyword)
(rule_requires name: (identifier) @function)
(rule_requires name: (qualified_name (identifier) @function))
(rule_excludes "excludes" @keyword)
(rule_excludes name: (identifier) @function)
(rule_excludes name: (qualified_name (identifier) @function))
(rule_rollout "rollout" @keyword)
(rule_rollout "percent" @keyword)
(rule_rollout "by" @keyword)
(rule_rollout "namespace" @keyword)
(active_from_clause "active_from" @keyword)
(active_until_clause "active_until" @keyword)
(expert_activation_group "activation_group" @keyword)
(expert_activation_group name: (identifier) @type)

;; Feature flags
(flag_declaration "flag" @keyword)
(flag_declaration name: (identifier) @type.definition)
(flag_declaration "type" @keyword)
(flag_declaration "boolean" @type.builtin)
(flag_declaration "multivariate" @type.builtin)
(flag_declaration "default" @keyword)
(variant_declaration "variant" @keyword)
(defaults_block "defaults" @keyword)
(flag_requires "requires" @keyword)
(flag_requires flag_name: (identifier) @type)
(flag_requires flag_name: (qualified_name (identifier) @type))
(flag_rule "when" @keyword)
(flag_rule "else" @keyword)
(flag_rule "then" @keyword)
(flag_rule "rollout" @keyword)
(flag_rule condition: (identifier) @type)
(flag_rule segment: (identifier) @type)
(flag_split_block "split" @keyword)
(flag_split_block "by" @keyword)
(flag_split_block "namespace" @keyword)
(flag_metadata key: (identifier) @property)

;; Blocks, bindings, lookups, joins, quantifiers & aggregates
(when_block "when" @keyword)
(when_block "segment" @keyword)
(when_block segment: (qualified_name (identifier) @type))
(when_block segment: (identifier) @type)

(expert_when_block "when" @keyword)
(expert_when_block "segment" @keyword)
(expert_when_block segment: (qualified_name (identifier) @type))
(expert_when_block segment: (identifier) @type)
(expert_when_for "for" @keyword)
(expert_when_within "within" @keyword)
(expert_when_stable_for "stable_for" @keyword)
(expert_when_stable_for "cycles" @keyword)
(expert_where_block "where" @keyword)
(expert_binding "bind" @keyword)
(expert_binding "in" @keyword)
(expert_binding name: (identifier) @variable.parameter)

(let_binding "let" @keyword)
(let_binding name: (identifier) @variable.parameter)

(lookup_expr "lookup" @keyword)
(lookup_expr table: (identifier) @type)
(lookup_where_clause "where" @keyword)
(lookup_order_clause "order" @keyword)
(lookup_order_clause "by" @keyword)
(lookup_order_clause column: (identifier) @property)
(lookup_order_clause direction: _ @keyword)
(lookup_else_clause "else" @keyword)

(join_expr_full "join" @keyword)
(join_expr_full "on" @keyword)
(join_expr_shorthand "join" @keyword)
(join_expr_shorthand "on" @keyword)
(join_expr_shorthand field: (identifier) @property)
(join_binding alias: (identifier) @variable.parameter)
(join_binding fact_type: (identifier) @type)
(join_including_self) @keyword

(then_block "then" @keyword)
(then_block action_name: (identifier) @function)
(otherwise_block "otherwise" @keyword)
(otherwise_block action_name: (identifier) @function)

(expert_then_block "then" @keyword)
(expert_then_block "assert" @keyword)
(expert_then_block "emit" @keyword)
(expert_then_block "retract" @keyword)
(expert_then_block "modify" @keyword)
(expert_then_block kind: _ @keyword)
(expert_then_block action_name: (identifier) @function)
(expert_set_block "set" @keyword)

(param_assignment key: (identifier) @property)

(quantifier_expr quantifier: _ @keyword)
(quantifier_expr var: (identifier) @variable.parameter)
(quantifier_expr "in" @keyword)
"any" @keyword
"all" @keyword
"none" @keyword

(aggregate_expr function: (identifier) @function.builtin)
(aggregate_expr "for" @keyword)
(aggregate_expr var: (identifier) @variable.parameter)
(aggregate_expr "in" @keyword)
`

func init() {
	if grammars.DetectLanguage("policy.arb") != nil {
		return
	}
	grammars.RegisterExtension(grammars.ExtensionEntry{
		Name:       "arbiter",
		Extensions: []string{".arb"},
		Aliases:    []string{"arbiter", "arb"},
		GenerateLanguage: func() (*gotreesitter.Language, error) {
			return arbitergrammar.Language()
		},
		HighlightQuery: arbiterHighlightQuery,
	})
}
