resource "aws_sns_topic" "operations" {
  name = "${local.name}-operations"
}

resource "aws_sns_topic_policy" "operations" {
  arn = aws_sns_topic.operations.arn
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "PublishFromMonitorAlarms"
      Effect    = "Allow"
      Principal = { Service = "cloudwatch.amazonaws.com" }
      Action    = "sns:Publish"
      Resource  = aws_sns_topic.operations.arn
      Condition = {
        StringEquals = { "aws:SourceAccount" = local.account }
        ArnLike      = { "aws:SourceArn" = "arn:aws:cloudwatch:${local.region}:${local.account}:alarm:${local.name}-*" }
      }
    }]
  })
}

resource "aws_sns_topic_subscription" "email" {
  count     = var.alert_email == "" ? 0 : 1
  topic_arn = aws_sns_topic.operations.arn
  protocol  = "email"
  endpoint  = var.alert_email
}

resource "aws_cloudwatch_metric_alarm" "errors" {
  alarm_name          = "${local.name}-errors"
  alarm_description   = "Monitor Designa failed to complete a check cycle."
  actions_enabled     = local.enabled
  alarm_actions       = [aws_sns_topic.operations.arn]
  ok_actions          = [aws_sns_topic.operations.arn]
  namespace           = "AWS/Lambda"
  metric_name         = "Errors"
  dimensions          = { FunctionName = aws_lambda_function.monitor.function_name }
  statistic           = "Sum"
  period              = 300
  evaluation_periods  = 1
  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = 1
  treat_missing_data  = "notBreaching"
}

resource "aws_cloudwatch_metric_alarm" "missing" {
  alarm_name          = "${local.name}-missing"
  alarm_description   = "Monitor Designa has missed two consecutive five-minute slots."
  actions_enabled     = local.enabled
  alarm_actions       = [aws_sns_topic.operations.arn]
  ok_actions          = [aws_sns_topic.operations.arn]
  evaluation_periods  = 2
  comparison_operator = "LessThanThreshold"
  threshold           = 1
  treat_missing_data  = "breaching"

  # CloudWatch can otherwise evaluate older datapoints when a slot is missing.
  metric_query {
    id          = "activity"
    expression  = "FILL(invocations, 0)"
    return_data = true
  }
  metric_query {
    id          = "invocations"
    return_data = false
    metric {
      namespace   = "AWS/Lambda"
      metric_name = "Invocations"
      dimensions  = { FunctionName = aws_lambda_function.monitor.function_name }
      period      = 300
      stat        = "Sum"
    }
  }
}

resource "aws_ce_cost_allocation_tag" "monitor" {
  count    = var.activate_cost_tag ? 1 : 0
  provider = aws.global
  tag_key  = "DesignaUptime"
  status   = "Active"
}

resource "aws_budgets_budget" "monitor" {
  provider     = aws.global
  name         = local.name
  budget_type  = "COST"
  limit_amount = "15"
  limit_unit   = "USD"
  time_unit    = "MONTHLY"

  cost_filter {
    name   = "TagKeyValue"
    values = [format("user:DesignaUptime$%s", local.name)]
  }

  dynamic "notification" {
    for_each = var.alert_email == "" ? [] : [5, 10, 15]
    content {
      comparison_operator        = "GREATER_THAN"
      notification_type          = "ACTUAL"
      threshold_type             = "ABSOLUTE_VALUE"
      threshold                  = notification.value
      subscriber_email_addresses = [var.alert_email]
    }
  }
}

output "alarms_topic_arn" {
  value = aws_sns_topic.operations.arn
}
