locals {
  state_arn = aws_s3_bucket.monitor["state"].arn
  site_arn  = aws_s3_bucket.monitor["site"].arn
  telegram_parameters = [
    for name in ["NOTIFICATION_TELEGRAM", "NOTIFICATION_TELEGRAM_BOT_KEY", "NOTIFICATION_TELEGRAM_CHAT_ID"] :
    "arn:aws:ssm:${local.region}:${local.account}:parameter/${local.name}/${name}"
  ]
}

resource "aws_cloudwatch_log_group" "monitor" {
  name              = "/aws/lambda/${local.name}"
  retention_in_days = 14
}

resource "aws_iam_role" "monitor" {
  name = "${local.name}-lambda"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Action    = "sts:AssumeRole"
      Principal = { Service = "lambda.amazonaws.com" }
    }]
  })
}

resource "aws_iam_role_policy" "monitor" {
  role = aws_iam_role.monitor.name
  name = local.name
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = concat([
      {
        Effect   = "Allow"
        Action   = ["logs:CreateLogStream", "logs:PutLogEvents"]
        Resource = "${aws_cloudwatch_log_group.monitor.arn}:*"
      },
      {
        Effect   = "Allow"
        Action   = "dynamodb:Query"
        Resource = aws_dynamodb_table.endpoints.arn
      },
      {
        # GetObject returns NoSuchKey instead of AccessDenied for missing objects.
        Effect   = "Allow"
        Action   = "s3:ListBucket"
        Resource = [local.state_arn, local.site_arn]
      },
      {
        Effect = "Allow"
        Action = ["s3:GetObject", "s3:PutObject"]
        Resource = [
          "${local.state_arn}/state.json",
          "${local.state_arn}/samples/*",
          "${local.state_arn}/days/*",
          "${local.state_arn}/events/*",
          "${local.state_arn}/reports/*",
          "${local.site_arn}/status.json",
        ]
      }
      ], var.mode == "live" ? [{
        Effect   = "Allow"
        Action   = ["ssm:GetParameters", "ssm:GetParameter"]
        Resource = local.telegram_parameters
    }] : [])
  })
}

resource "aws_lambda_function" "monitor" {
  function_name                  = local.name
  role                           = aws_iam_role.monitor.arn
  runtime                        = "provided.al2023"
  handler                        = "bootstrap"
  architectures                  = ["arm64"]
  memory_size                    = 256
  timeout                        = 150
  reserved_concurrent_executions = 1
  filename                       = local.artifact
  source_code_hash               = fileexists(local.artifact) ? filebase64sha256(local.artifact) : null
  environment {
    variables = {
      TABLE_NAME   = aws_dynamodb_table.endpoints.name
      STATE_BUCKET = aws_s3_bucket.monitor["state"].id
      SITE_BUCKET  = aws_s3_bucket.monitor["site"].id
      MODE         = var.mode == "live" ? "live" : "pilot"
    }
  }
  lifecycle {
    precondition {
      condition     = fileexists(local.artifact)
      error_message = "Build build/monitor.zip before planning or deploying the monitor."
    }
  }
  depends_on = [aws_iam_role_policy.monitor, aws_s3_bucket_versioning.state]
}

# A second, overlapping invocation should never outlive its intended check slot.
resource "aws_lambda_function_event_invoke_config" "monitor" {
  function_name                = aws_lambda_function.monitor.function_name
  maximum_event_age_in_seconds = 120
  maximum_retry_attempts       = 0
}

resource "aws_scheduler_schedule_group" "monitor" {
  name = local.name
}

resource "aws_iam_role" "scheduler" {
  name = "${local.name}-scheduler"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Action    = "sts:AssumeRole"
      Principal = { Service = "scheduler.amazonaws.com" }
      Condition = {
        StringEquals = {
          "aws:SourceAccount" = local.account
          "aws:SourceArn"     = aws_scheduler_schedule_group.monitor.arn
        }
      }
    }]
  })
}

resource "aws_iam_role_policy" "scheduler" {
  role = aws_iam_role.scheduler.name
  name = local.name
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = "lambda:InvokeFunction"
      Resource = aws_lambda_function.monitor.arn
    }]
  })
}

resource "aws_scheduler_schedule" "monitor" {
  name                         = local.name
  group_name                   = aws_scheduler_schedule_group.monitor.name
  state                        = local.enabled ? "ENABLED" : "DISABLED"
  schedule_expression          = "cron(0/5 * * * ? *)"
  schedule_expression_timezone = "UTC"
  flexible_time_window {
    mode = "OFF"
  }
  target {
    arn      = aws_lambda_function.monitor.arn
    role_arn = aws_iam_role.scheduler.arn
    # Keep literal angle brackets for EventBridge Scheduler context substitution.
    input = "{\"scheduledTime\":\"<aws.scheduler.scheduled-time>\"}"
    retry_policy {
      maximum_event_age_in_seconds = 60
      maximum_retry_attempts       = 1
    }
  }
  depends_on = [
    aws_lambda_function_event_invoke_config.monitor,
    aws_iam_role_policy.scheduler,
    aws_pricingplanmanager_subscription.site,
  ]
}

output "function_name" {
  value = aws_lambda_function.monitor.function_name
}
