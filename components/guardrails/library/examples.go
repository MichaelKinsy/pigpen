// Code generated from ../port/oracle/extensions/guardrails/commands/settings/examples.ts. DO NOT EDIT.

package guardrails

// POLICY_EXAMPLES and COMMAND_EXAMPLES are the preset tables the examples
// command offers (commands/settings/examples.ts).

var POLICY_EXAMPLES = []PolicyExample{
	{Label: "Secrets (.env)", Description: "Blocks common dotenv files that usually contain secrets, while allowing sample and example env files.", Rule: PolicyRule{ID: "example-secret-env-files", Name: "Secret env files", Description: "Block .env files and variants", Patterns: []PatternConfig{{Pattern: ".env"}, {Pattern: ".env.*"}}, AllowedPatterns: []PatternConfig{{Pattern: ".env.example"}, {Pattern: "*.sample.env"}}, Protection: "noAccess", OnlyIfExists: boolPtr(true), Enabled: boolPtr(true)}},
	{Label: "Logs (*.log)", Description: "Makes log and output files read-only so the agent can inspect them without accidentally rewriting them.", Rule: PolicyRule{ID: "example-log-files", Name: "Log files", Description: "Treat log files as read-only", Patterns: []PatternConfig{{Pattern: "*.log"}, {Pattern: "*.out"}}, Protection: "readOnly", OnlyIfExists: boolPtr(true), Enabled: boolPtr(true)}},
	{Label: "Regex env", Description: "Shows how to use regex patterns to protect .env and .env.* files with a precise exception for .env.example.", Rule: PolicyRule{ID: "example-regex-env", Name: "Regex env files", Description: "Regex example for env files", Patterns: []PatternConfig{{Pattern: "^\\.env(\\..+)?$", Regex: true}}, AllowedPatterns: []PatternConfig{{Pattern: "^\\.env\\.example$", Regex: true}}, Protection: "noAccess", OnlyIfExists: boolPtr(true), Enabled: boolPtr(true)}},
	{Label: "SSH keys", Description: "Blocks common SSH private key formats while allowing public key files.", Rule: PolicyRule{ID: "example-ssh-keys", Name: "SSH keys", Description: "Block SSH private key files", Patterns: []PatternConfig{{Pattern: "*.pem"}, {Pattern: "*_rsa"}, {Pattern: "*_ed25519"}}, AllowedPatterns: []PatternConfig{{Pattern: "*.pub"}}, Protection: "noAccess", OnlyIfExists: boolPtr(true), Enabled: boolPtr(true)}},
	{Label: "AWS credentials", Description: "Blocks AWS CLI credential and config files that may contain access keys, profiles, and account details.", Rule: PolicyRule{ID: "example-aws-credentials", Name: "AWS credentials", Description: "Block AWS credentials and config files", Patterns: []PatternConfig{{Pattern: ".aws/credentials"}, {Pattern: ".aws/config"}}, Protection: "noAccess", OnlyIfExists: boolPtr(true), Enabled: boolPtr(true)}},
	{Label: "Database files", Description: "Makes SQLite and database files read-only to avoid accidental data changes.", Rule: PolicyRule{ID: "example-database-files", Name: "Database files", Description: "Protect database files from modification", Patterns: []PatternConfig{{Pattern: "*.db"}, {Pattern: "*.sqlite"}, {Pattern: "*.sqlite3"}}, Protection: "readOnly", OnlyIfExists: boolPtr(true), Enabled: boolPtr(true)}},
	{Label: "Kubernetes secrets", Description: "Blocks kubeconfig-style files that can contain cluster credentials and sensitive Kubernetes access details.", Rule: PolicyRule{ID: "example-k8s-secrets", Name: "Kubernetes secrets", Description: "Block kubectl config and secrets", Patterns: []PatternConfig{{Pattern: ".kube/config"}, {Pattern: "*kubeconfig*"}}, Protection: "noAccess", OnlyIfExists: boolPtr(true), Enabled: boolPtr(true)}},
	{Label: "Certificates", Description: "Blocks certificate and private key files while allowing certificate signing requests.", Rule: PolicyRule{ID: "example-certificates", Name: "Certificates", Description: "Block certificate and key files", Patterns: []PatternConfig{{Pattern: "*.crt"}, {Pattern: "*.key"}, {Pattern: "*.p12"}}, AllowedPatterns: []PatternConfig{{Pattern: "*.csr"}}, Protection: "noAccess", OnlyIfExists: boolPtr(true), Enabled: boolPtr(true)}},
}

var COMMAND_EXAMPLES = []CommandExample{
	{Label: "Homebrew", Description: "Prompts before Homebrew commands, useful on machines where package installs should go through Nix.", Pattern: PatternConfig{Pattern: "brew", Description: "Homebrew package manager"}},
	{Label: "Docker secrets", Description: "Prompts before docker inspect because container metadata can expose environment variables and mounted secrets.", Pattern: PatternConfig{Pattern: "docker inspect", Description: "Docker inspect (may expose env vars)"}},
	{Label: "Terraform apply", Description: "Prompts before Terraform applies infrastructure changes.", Pattern: PatternConfig{Pattern: "terraform apply", Description: "Terraform infrastructure changes"}},
	{Label: "Terraform destroy", Description: "Prompts before Terraform destroys infrastructure resources.", Pattern: PatternConfig{Pattern: "terraform destroy", Description: "Terraform infrastructure destruction"}},
	{Label: "kubectl delete", Description: "Prompts before deleting Kubernetes resources.", Pattern: PatternConfig{Pattern: "kubectl delete", Description: "Kubernetes resource deletion"}},
	{Label: "docker system prune", Description: "Prompts before Docker cleanup commands that can remove images, containers, volumes, or build cache.", Pattern: PatternConfig{Pattern: "docker system prune", Description: "Docker system cleanup"}},
	{Label: "git push --force", Description: "Prompts before force-pushing Git history. Uses regex so the flag is caught regardless of its position in the command (e.g. `git push origin main --force` or `-f` at the end).", Pattern: PatternConfig{Pattern: "git push .*(-f(?=\\s|$)|--force(?!-with-lease)|--force-with-lease)", Description: "Git force push (any variant: --force, --force-with-lease, -f)", Regex: true}},
	{Label: "npm publish", Description: "Prompts before publishing npm packages.", Pattern: PatternConfig{Pattern: "npm publish", Description: "NPM package publishing"}},
	{Label: "yarn publish", Description: "Prompts before publishing Yarn packages.", Pattern: PatternConfig{Pattern: "yarn publish", Description: "Yarn package publishing"}},
	{Label: "pnpm publish", Description: "Prompts before publishing pnpm packages.", Pattern: PatternConfig{Pattern: "pnpm publish", Description: "PNPM package publishing"}},
	{Label: "drop database", Description: "Prompts before SQL statements that drop an entire database.", Pattern: PatternConfig{Pattern: "DROP DATABASE", Description: "SQL database drop"}},
	{Label: "drop table", Description: "Prompts before SQL statements that drop tables.", Pattern: PatternConfig{Pattern: "DROP TABLE", Description: "SQL table drop"}},
	{Label: "dbt run", Description: "Prompts before running dbt models that may transform warehouse data.", Pattern: PatternConfig{Pattern: "dbt run", Description: "dbt model execution"}},
	{Label: "dbt seed", Description: "Prompts before loading dbt seed data into a warehouse.", Pattern: PatternConfig{Pattern: "dbt seed", Description: "dbt seed data loading"}},
	{Label: "aws s3 rm", Description: "Prompts before deleting AWS S3 objects.", Pattern: PatternConfig{Pattern: "aws s3 rm", Description: "AWS S3 object deletion"}},
	{Label: "aws iam", Description: "Prompts before AWS IAM commands that may change identities or permissions.", Pattern: PatternConfig{Pattern: "aws iam", Description: "AWS IAM permission changes"}},
	{Label: "aws ec2 terminate", Description: "Prompts before terminating AWS EC2 instances.", Pattern: PatternConfig{Pattern: "aws ec2 terminate-instances", Description: "AWS EC2 instance termination"}},
	{Label: "kubectl apply", Description: "Prompts before applying Kubernetes resource changes.", Pattern: PatternConfig{Pattern: "kubectl apply", Description: "Kubernetes resource application"}},
	{Label: "kubectl scale", Description: "Prompts before scaling Kubernetes workloads.", Pattern: PatternConfig{Pattern: "kubectl scale", Description: "Kubernetes scaling operation"}},
	{Label: "docker rm", Description: "Prompts before removing Docker containers.", Pattern: PatternConfig{Pattern: "docker rm", Description: "Docker container removal"}},
	{Label: "docker rmi", Description: "Prompts before removing Docker images.", Pattern: PatternConfig{Pattern: "docker rmi", Description: "Docker image removal"}},
	{Label: "docker compose down", Description: "Prompts before tearing down Docker Compose services.", Pattern: PatternConfig{Pattern: "docker compose down", Description: "Docker Compose service teardown"}},
	{Label: "terraform import", Description: "Prompts before importing existing infrastructure into Terraform state.", Pattern: PatternConfig{Pattern: "terraform import", Description: "Terraform resource import"}},
	{Label: "gcloud compute delete", Description: "Prompts before deleting Google Cloud compute instances.", Pattern: PatternConfig{Pattern: "gcloud compute instances delete", Description: "GCP compute instance deletion"}},
	{Label: "gcloud iam", Description: "Prompts before Google Cloud IAM commands that may change permissions.", Pattern: PatternConfig{Pattern: "gcloud iam", Description: "GCP IAM permission changes"}},
	{Label: "gcloud sql delete", Description: "Prompts before deleting Google Cloud SQL instances.", Pattern: PatternConfig{Pattern: "gcloud sql instances delete", Description: "GCP Cloud SQL instance deletion"}},
}

type PolicyExample struct {
	Label       string
	Description string
	Rule        PolicyRule
}

type CommandExample struct {
	Label       string
	Description string
	Pattern     PatternConfig
}