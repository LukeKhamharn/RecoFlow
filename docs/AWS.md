# Optional AWS deployment

These files implement the cloud deployment plan, but have not been deployed in
an AWS account. Run the local demo and benchmarks before creating resources.
Native provider validation and an account-specific plan are required on your
machine. This environment only checks Terraform syntax/format when available.
Terraform initialization succeeded here, but schema validation was blocked by
an AWS provider plugin startup failure; see `reports/terraform-validate.txt`.

## What it creates

- Two public and two private subnets in two Availability Zones.
- HTTPS ALB, restricted to your public IPv4 /32.
- ECS Fargate task bundles containing API, ranker, and worker; desired count
  initially zero. Set it to two after seeding.
- RDS PostgreSQL 17 and a single Redis/ElastiCache primary in private subnets.
- ECR repositories, CloudWatch logs, execution role, security groups.
- RDS-managed password in Secrets Manager; your auth secret is supplied by ARN.

This is a cost-conscious demonstration, not an HA database deployment. RDS is
single-AZ and Redis has no replica. App tasks use public subnets/public IPs for
image pulls and logs, with inbound access restricted to the ALB security group;
this avoids a NAT gateway. Redis uses TLS; PostgreSQL verifies the RDS certificate
using the bundled AWS CA bundle. gRPC stays on task-local loopback. HTTPS
terminates at the ALB; ALB-to-API traffic is HTTP within the VPC.

Charges include Fargate, ALB, public IPv4, RDS, ElastiCache, ECR, logs, secrets and
data transfer. Review current regional prices and `terraform plan`; there is no
free-tier assumption or promise of a specific bill.

## Prerequisites

- AWS credentials authorized to create the listed resources.
- AWS CLI, Terraform 1.9+, Docker Desktop with Buildx, Python 3.
- A domain you control and an **issued ACM certificate in the deployment region**.
- A Secrets Manager secret containing a random raw string of at least 32
  characters (not a JSON object), for `AUTH_SECRET`.

Create the secret through AWS Secrets Manager. Do not put its value in Terraform
variables or commit it to git. A customer-managed KMS key would require additional
execution-role KMS permissions; this template assumes the default secret key.

## Provision, publish, seed, start

```sh
cp infra/aws/terraform.tfvars.example infra/aws/terraform.tfvars
```

Edit your CIDR, certificate ARN, secret ARN and region. Leave `desired_count=0`.

```sh
terraform -chdir=infra/aws init
terraform -chdir=infra/aws validate
terraform -chdir=infra/aws plan -out=cluster.tfplan
terraform -chdir=infra/aws apply cluster.tfplan
python3 scripts/aws_publish.py
```

The publisher builds Linux/amd64 images (including on Apple Silicon), pushes them
to ECR, and runs a one-off ECS seed task. A successful exit means the schema and
default synthetic data were created. Inspect `/ecs/recoflow` logs if it fails.
It does not run Terraform or create the infrastructure itself.

Then edit `desired_count=2` in your `.tfvars`, review another plan and apply:

```sh
terraform -chdir=infra/aws plan
terraform -chdir=infra/aws apply
terraform -chdir=infra/aws output -json deployment
```

Point the DNS name covered by your certificate to the returned `alb_dns` using
your DNS provider's CNAME/alias feature. Terraform does not manage your domain.
Do not disable certificate verification to work around a name mismatch.

Export the same auth secret locally without writing it to source files, set
`BASE_URL=https://your-domain`, and run `python3 scripts/demo.py`. Keep the secret
out of shell history; read it from an environment manager or secret store.

## Operating limitations

The API and worker currently use the RDS master login for demo simplicity. Before
real deployment, create a restricted application role and a separate migration
role. There is no production secret rotation orchestration or automated schema
migration pipeline. The included seed script is idempotent for the initial schema,
not a general migration tool.

API is the essential ECS container. Ranker/worker are nonessential so the API can
continue with fallbacks if they exit; a failed sidecar must be restarted by
replacing its task (for example, a controlled service deployment). This template
does not claim automatic sidecar recovery or independent service autoscaling.
Watch fallback rates and worker backlog, not just ALB health.

For new images, use a new immutable tag in `terraform.tfvars`, publish images,
and apply the new task definition. Avoid overwriting tags during measurement.
Protect Terraform state; it contains infrastructure details even though secret
values are not Terraform inputs.

## Cleanup

This demo intentionally allows destruction: RDS skips a final snapshot, cache
data is disposable, and ECR repositories allow image deletion. Export any evidence
or data you want before cleanup.

```sh
terraform -chdir=infra/aws plan -destroy
terraform -chdir=infra/aws destroy
```

Confirm resources are gone in AWS. The existing ACM certificate, DNS record, and
auth secret you provided are outside Terraform ownership and require separate
cleanup if created only for this project. Stopping app tasks alone leaves other
billable resources running.
