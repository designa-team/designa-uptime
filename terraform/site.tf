locals {
  web = "${path.module}/../web"
  # Only the app entry points and static branding are publishable. In
  # particular dev fixtures and status.json never come from the web tree.
  assets = {
    "index.html"        = "text/html; charset=utf-8"
    "styles.css"        = "text/css; charset=utf-8"
    "app.js"            = "text/javascript; charset=utf-8"
    "designa.svg"       = "image/svg+xml"
    "icon.svg"          = "image/svg+xml"
    "inter.woff2"       = "font/woff2"
    "inter-license.txt" = "text/plain; charset=utf-8"
    "designa-bg.jpg"    = "image/jpeg"
  }
}

resource "aws_wafv2_web_acl" "site" {
  provider = aws.global
  name     = local.name
  scope    = "CLOUDFRONT"

  default_action {
    allow {}
  }
  rule {
    name     = "RateLimit"
    priority = 1
    action {
      block {}
    }
    statement {
      rate_based_statement {
        aggregate_key_type = "IP"
        limit              = 2000
      }
    }
    visibility_config {
      cloudwatch_metrics_enabled = true
      metric_name                = "${local.name}-rate-limit"
      sampled_requests_enabled   = false
    }
  }
  visibility_config {
    cloudwatch_metrics_enabled = true
    metric_name                = local.name
    sampled_requests_enabled   = false
  }
}

resource "aws_cloudfront_origin_access_control" "site" {
  provider                          = aws.global
  name                              = local.name
  origin_access_control_origin_type = "s3"
  signing_behavior                  = "always"
  signing_protocol                  = "sigv4"
}

# Free supports managed policies. Freshness is set by each object's Cache-Control.
data "aws_cloudfront_cache_policy" "site" {
  provider = aws.global
  name     = "Managed-CachingOptimized"
}

data "aws_cloudfront_response_headers_policy" "site" {
  provider = aws.global
  name     = "Managed-SecurityHeadersPolicy"
}

resource "aws_cloudfront_distribution" "site" {
  provider            = aws.global
  enabled             = true
  is_ipv6_enabled     = true
  comment             = "Monitor Designa"
  default_root_object = "index.html"
  web_acl_id          = aws_wafv2_web_acl.site.arn

  origin {
    domain_name              = aws_s3_bucket.monitor["site"].bucket_regional_domain_name
    origin_id                = local.name
    origin_access_control_id = aws_cloudfront_origin_access_control.site.id
  }
  default_cache_behavior {
    target_origin_id           = local.name
    allowed_methods            = ["GET", "HEAD"]
    cached_methods             = ["GET", "HEAD"]
    viewer_protocol_policy     = "redirect-to-https"
    compress                   = true
    cache_policy_id            = data.aws_cloudfront_cache_policy.site.id
    response_headers_policy_id = data.aws_cloudfront_response_headers_policy.site.id
  }
  restrictions {
    geo_restriction {
      restriction_type = "none"
    }
  }
  viewer_certificate {
    cloudfront_default_certificate = true
  }
}

resource "aws_pricingplanmanager_subscription" "site" {
  provider      = aws.global
  plan_family   = "CloudFront"
  plan_tier     = "FREE"
  resource_arns = [aws_cloudfront_distribution.site.arn, aws_wafv2_web_acl.site.arn]
  lifecycle {
    postcondition {
      condition     = self.status == "ACTIVE"
      error_message = "The CloudFront Free subscription must be active before publishing. Check the subscription and WAF charges."
    }
  }
}

resource "aws_s3_bucket_policy" "site" {
  bucket = aws_s3_bucket.monitor["site"].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "cloudfront.amazonaws.com" }
      Action    = "s3:GetObject"
      Resource  = [for file in concat(keys(local.assets), ["status.json"]) : "${local.site_arn}/${file}"]
      Condition = {
        StringEquals = { "AWS:SourceArn" = aws_cloudfront_distribution.site.arn }
      }
    }]
  })
  depends_on = [aws_s3_bucket_public_access_block.monitor, aws_pricingplanmanager_subscription.site]
}

resource "aws_s3_object" "assets" {
  for_each      = local.assets
  bucket        = aws_s3_bucket.monitor["site"].id
  key           = each.key
  source        = "${local.web}/${each.key}"
  source_hash   = fileexists("${local.web}/${each.key}") ? filesha256("${local.web}/${each.key}") : null
  content_type  = each.value
  cache_control = "public, max-age=60"

  lifecycle {
    precondition {
      condition     = fileexists("${local.web}/${each.key}")
      error_message = "Missing web asset ${each.key}."
    }
  }
  depends_on = [aws_s3_bucket_policy.site]
}

output "site_url" {
  value      = "https://${aws_cloudfront_distribution.site.domain_name}"
  depends_on = [aws_s3_object.assets]
}
