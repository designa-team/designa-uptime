# This small, local state only provisions the dedicated remote backend.
terraform {
  required_version = ">= 1.12, < 2"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.75.0"
    }
  }
}

provider "aws" {
  region = "mx-central-1"
  default_tags {
    tags = { Project = "designa-uptime" }
  }
}

data "aws_caller_identity" "current" {}

resource "aws_s3_bucket" "terraform" {
  bucket = "designa-uptime-tfstate-${data.aws_caller_identity.current.account_id}-mx-central-1"
  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_s3_bucket_public_access_block" "terraform" {
  bucket                  = aws_s3_bucket.terraform.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_versioning" "terraform" {
  bucket = aws_s3_bucket.terraform.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_server_side_encryption_configuration" "terraform" {
  bucket = aws_s3_bucket.terraform.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

output "bucket_name" {
  value = aws_s3_bucket.terraform.id
}
