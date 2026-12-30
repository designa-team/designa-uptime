# The CLI owns the catalog rows. Terraform manages only the table.
resource "aws_dynamodb_table" "endpoints" {
  name                        = "${local.name}-endpoints"
  billing_mode                = "PAY_PER_REQUEST"
  deletion_protection_enabled = true
  hash_key                    = "pk"
  range_key                   = "slug"

  attribute {
    name = "pk"
    type = "S"
  }
  attribute {
    name = "slug"
    type = "S"
  }
}

resource "aws_s3_bucket" "monitor" {
  for_each = toset(["state", "site"])
  bucket   = "${local.name}-${each.key}-${local.account}-${local.region}"
}

resource "aws_s3_bucket_public_access_block" "monitor" {
  for_each                = aws_s3_bucket.monitor
  bucket                  = each.value.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_server_side_encryption_configuration" "monitor" {
  for_each = aws_s3_bucket.monitor
  bucket   = each.value.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

resource "aws_s3_bucket_versioning" "state" {
  bucket = aws_s3_bucket.monitor["state"].id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_lifecycle_configuration" "state" {
  bucket = aws_s3_bucket_versioning.state.bucket

  dynamic "rule" {
    for_each = { "samples/" = 90, "days/" = 730, "reports/" = 90 }
    content {
      id     = "expire-${trimsuffix(rule.key, "/")}"
      status = "Enabled"
      filter {
        prefix = rule.key
      }
      expiration {
        days = rule.value
      }
    }
  }

  rule {
    id     = "remove-obsolete-versions"
    status = "Enabled"
    filter {}
    noncurrent_version_expiration {
      noncurrent_days = 1
    }
    expiration {
      expired_object_delete_marker = true
    }
  }
}

output "table_name" {
  value = aws_dynamodb_table.endpoints.name
}

output "state_bucket" {
  value = aws_s3_bucket.monitor["state"].id
}

output "site_bucket" {
  value = aws_s3_bucket.monitor["site"].id
}
