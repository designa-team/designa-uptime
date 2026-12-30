terraform {
  required_version = ">= 1.12, < 2"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.75.0"
    }
  }
  backend "s3" {
    region       = "mx-central-1"
    key          = "designa-uptime/terraform.tfstate"
    encrypt      = true
    use_lockfile = true
  }
}

variable "mode" {
  description = "paused stops the schedule, pilot monitors silently and live enables Telegram."
  type        = string
  default     = "pilot"
  validation {
    condition     = contains(["paused", "pilot", "live"], var.mode)
    error_message = "mode must be paused, pilot or live."
  }
}

variable "alert_email" {
  description = "Optional destination for operational alarms and the spending budget."
  type        = string
  default     = ""
  validation {
    condition     = var.alert_email == "" || can(regex("^[^@[:space:]]+@[^@[:space:]]+[.][^@[:space:]]+$", var.alert_email))
    error_message = "Set a valid alert email address or leave it empty."
  }
}

variable "activate_cost_tag" {
  description = "Enable only after the dedicated DesignaUptime tag appears in AWS Billing (up to 24 h after first use)."
  type        = bool
  default     = false
}

locals {
  name     = "designa-uptime"
  tags     = { Project = local.name, DesignaUptime = local.name }
  region   = "mx-central-1"
  account  = data.aws_caller_identity.current.account_id
  artifact = "${path.module}/../build/monitor.zip"
  enabled  = var.mode != "paused"
}

provider "aws" {
  region = local.region
  default_tags {
    tags = local.tags
  }
}

provider "aws" {
  alias  = "global"
  region = "us-east-1"
  default_tags {
    tags = local.tags
  }
}

data "aws_caller_identity" "current" {}
