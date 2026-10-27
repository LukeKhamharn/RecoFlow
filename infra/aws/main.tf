terraform {
  required_version = ">= 1.9, < 2.0"
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 6.0" }
  }
}
provider "aws" {
  region = var.region
  default_tags { tags = { Project = "recoflow" } }
}
variable "region" { default = "us-east-1" }
variable "admin_cidr" {
  type = string
  validation {
    condition     = can(cidrhost(var.admin_cidr, 0)) && endswith(var.admin_cidr, "/32")
    error_message = "Use your public IPv4 /32."
  }
}
variable "certificate_arn" { type = string }
variable "auth_secret_arn" { type = string }
variable "image_tag" { default = "v1" }
variable "desired_count" {
  default = 0
  validation {
    condition     = var.desired_count >= 0 && var.desired_count <= 4
    error_message = "Demo supports 0..4 application tasks."
  }
}
data "aws_availability_zones" "available" { state = "available" }
resource "aws_vpc" "main" {
  cidr_block           = "10.80.0.0/16"
  enable_dns_support   = true
  enable_dns_hostnames = true
}
resource "aws_internet_gateway" "main" { vpc_id = aws_vpc.main.id }
resource "aws_subnet" "public" {
  count                   = 2
  vpc_id                  = aws_vpc.main.id
  cidr_block              = "10.80.${count.index + 1}.0/24"
  availability_zone       = data.aws_availability_zones.available.names[count.index]
  map_public_ip_on_launch = true
}
resource "aws_subnet" "private" {
  count             = 2
  vpc_id            = aws_vpc.main.id
  cidr_block        = "10.80.${count.index + 11}.0/24"
  availability_zone = data.aws_availability_zones.available.names[count.index]
}
resource "aws_route_table" "public" {
  vpc_id = aws_vpc.main.id
  route {
    cidr_block = "0.0.0.0/0"
    gateway_id = aws_internet_gateway.main.id
  }
}
resource "aws_route_table_association" "public" {
  count          = 2
  subnet_id      = aws_subnet.public[count.index].id
  route_table_id = aws_route_table.public.id
}
resource "aws_security_group" "lb" {
  name_prefix = "recoflow-lb-"
  vpc_id      = aws_vpc.main.id
  ingress {
    from_port   = 443
    to_port     = 443
    protocol    = "tcp"
    cidr_blocks = [var.admin_cidr]
  }
  egress {
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }
}
resource "aws_security_group" "app" {
  name_prefix = "recoflow-app-"
  vpc_id      = aws_vpc.main.id
  ingress {
    from_port       = 8080
    to_port         = 8080
    protocol        = "tcp"
    security_groups = [aws_security_group.lb.id]
  }
  egress {
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }
}
resource "aws_security_group" "data" {
  name_prefix = "recoflow-data-"
  vpc_id      = aws_vpc.main.id
  dynamic "ingress" {
    for_each = [5432, 6379]
    content {
      from_port       = ingress.value
      to_port         = ingress.value
      protocol        = "tcp"
      security_groups = [aws_security_group.app.id]
    }
  }
}
resource "aws_db_subnet_group" "main" { subnet_ids = aws_subnet.private[*].id }
resource "aws_db_instance" "main" {
  identifier_prefix           = "recoflow-"
  engine                      = "postgres"
  engine_version              = "17"
  instance_class              = "db.t4g.micro"
  allocated_storage           = 20
  storage_encrypted           = true
  db_name                     = "reco"
  username                    = "reco"
  manage_master_user_password = true
  db_subnet_group_name        = aws_db_subnet_group.main.name
  vpc_security_group_ids      = [aws_security_group.data.id]
  publicly_accessible         = false
  multi_az                    = false
  backup_retention_period     = 1
  skip_final_snapshot         = true
  deletion_protection         = false
}
resource "aws_elasticache_subnet_group" "main" {
  name       = "recoflow-cache"
  subnet_ids = aws_subnet.private[*].id
}
resource "aws_elasticache_replication_group" "main" {
  replication_group_id       = "recoflow-cache"
  description                = "Disposable recommendation cache"
  engine                     = "redis"
  engine_version             = "7.1"
  node_type                  = "cache.t4g.micro"
  num_cache_clusters         = 1
  automatic_failover_enabled = false
  at_rest_encryption_enabled = true
  transit_encryption_enabled = true
  subnet_group_name          = aws_elasticache_subnet_group.main.name
  security_group_ids         = [aws_security_group.data.id]
}
resource "aws_ecr_repository" "image" {
  for_each     = toset(["api", "ranker"])
  name         = "recoflow-${each.key}"
  force_delete = true
  image_scanning_configuration { scan_on_push = true }
}
resource "aws_cloudwatch_log_group" "app" {
  name              = "/ecs/recoflow"
  retention_in_days = 7
}
resource "aws_iam_role" "execution" {
  name_prefix        = "recoflow-execution-"
  assume_role_policy = jsonencode({ Version = "2012-10-17", Statement = [{ Effect = "Allow", Principal = { Service = "ecs-tasks.amazonaws.com" }, Action = "sts:AssumeRole" }] })
}
resource "aws_iam_role_policy_attachment" "execution" {
  role       = aws_iam_role.execution.name
  policy_arn = "arn:aws:iam::aws:policy/service-role/AmazonECSTaskExecutionRolePolicy"
}
resource "aws_iam_role_policy" "secrets" {
  role   = aws_iam_role.execution.id
  policy = jsonencode({ Version = "2012-10-17", Statement = [{ Effect = "Allow", Action = ["secretsmanager:GetSecretValue"], Resource = [var.auth_secret_arn, aws_db_instance.main.master_user_secret[0].secret_arn] }] })
}
resource "aws_ecs_cluster" "main" { name = "recoflow" }
locals {
  common_env = [
    { name = "DB_HOST", value = aws_db_instance.main.address },
    { name = "DB_USER", value = "reco" },
    { name = "DB_SSLROOTCERT", value = "/app/rds-global.pem" },
    { name = "REDIS_ADDR", value = "${aws_elasticache_replication_group.main.primary_endpoint_address}:6379" },
    { name = "REDIS_TLS", value = "true" },
    { name = "RANKER_ADDR", value = "127.0.0.1:50051" },
    { name = "HTTP_ADDR", value = "0.0.0.0:8080" }
  ]
  secrets = [
    { name = "DB_PASSWORD", valueFrom = "${aws_db_instance.main.master_user_secret[0].secret_arn}:password::" },
    { name = "AUTH_SECRET", valueFrom = var.auth_secret_arn }
  ]
  logs = { logDriver = "awslogs", options = { awslogs-group = aws_cloudwatch_log_group.app.name, awslogs-region = var.region, awslogs-stream-prefix = "recoflow" } }
}
resource "aws_ecs_task_definition" "main" {
  family                   = "recoflow"
  network_mode             = "awsvpc"
  requires_compatibilities = ["FARGATE"]
  cpu                      = "512"
  memory                   = "1024"
  execution_role_arn       = aws_iam_role.execution.arn
  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "X86_64"
  }
  container_definitions = jsonencode([
    { name = "api", image = "${aws_ecr_repository.image["api"].repository_url}:${var.image_tag}", essential = true, command = ["api"], environment = local.common_env, secrets = local.secrets, portMappings = [{ containerPort = 8080, protocol = "tcp" }], logConfiguration = local.logs },
    { name = "worker", image = "${aws_ecr_repository.image["api"].repository_url}:${var.image_tag}", essential = false, command = ["worker"], environment = local.common_env, secrets = local.secrets, logConfiguration = local.logs },
    { name = "ranker", image = "${aws_ecr_repository.image["ranker"].repository_url}:${var.image_tag}", essential = false, environment = [{ name = "RANK_ADDR", value = "127.0.0.1:50051" }], logConfiguration = local.logs }
  ])
}
resource "aws_lb" "main" {
  name               = "recoflow"
  load_balancer_type = "application"
  subnets            = aws_subnet.public[*].id
  security_groups    = [aws_security_group.lb.id]
}
resource "aws_lb_target_group" "api" {
  name        = "recoflow-api"
  port        = 8080
  protocol    = "HTTP"
  target_type = "ip"
  vpc_id      = aws_vpc.main.id
  health_check { path = "/readyz" }
}
resource "aws_lb_listener" "https" {
  load_balancer_arn = aws_lb.main.arn
  port              = 443
  protocol          = "HTTPS"
  certificate_arn   = var.certificate_arn
  ssl_policy        = "ELBSecurityPolicy-TLS13-1-2-2021-06"
  default_action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.api.arn
  }
}
resource "aws_ecs_service" "main" {
  name                              = "recoflow"
  cluster                           = aws_ecs_cluster.main.id
  task_definition                   = aws_ecs_task_definition.main.arn
  desired_count                     = var.desired_count
  launch_type                       = "FARGATE"
  platform_version                  = "1.4.0"
  health_check_grace_period_seconds = 30
  deployment_circuit_breaker {
    enable   = true
    rollback = true
  }
  network_configuration {
    subnets          = aws_subnet.public[*].id
    security_groups  = [aws_security_group.app.id]
    assign_public_ip = true
  }
  load_balancer {
    target_group_arn = aws_lb_target_group.api.arn
    container_name   = "api"
    container_port   = 8080
  }
  depends_on = [aws_lb_listener.https, aws_iam_role_policy.secrets, aws_iam_role_policy_attachment.execution, aws_route_table_association.public]
}
output "deployment" {
  value = {
    region            = var.region, cluster = aws_ecs_cluster.main.name, service = aws_ecs_service.main.name,
    task_definition   = aws_ecs_task_definition.main.arn, subnets = aws_subnet.public[*].id,
    security_group    = aws_security_group.app.id, alb_dns = aws_lb.main.dns_name,
    api_repository    = aws_ecr_repository.image["api"].repository_url,
    ranker_repository = aws_ecr_repository.image["ranker"].repository_url,
    image_tag         = var.image_tag
  }
}
