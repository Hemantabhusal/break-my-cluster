locals {
  namespaces = toset([
    "argocd",
    "argo-rollouts",
    "portal-fragile",
    "portal-resilient",
    "game",
    "monitoring",
  ])
}

resource "kubernetes_namespace_v1" "project" {
  for_each = local.namespaces

  metadata {
    name = each.key
    labels = {
      "app.kubernetes.io/part-of" = "break-my-cluster"
    }
  }
}

resource "helm_release" "argocd" {
  name       = "argocd"
  repository = "https://argoproj.github.io/argo-helm"
  chart      = "argo-cd"
  version    = "7.8.23"
  namespace  = kubernetes_namespace_v1.project["argocd"].metadata[0].name
  timeout    = 600

  values = [
    yamlencode({
      crds = {
        install = true
      }
      dex = {
        enabled = false
      }
      notifications = {
        enabled = false
      }
      configs = {
        params = {
          "server.insecure" = true
        }
      }
      controller = {
        resources = {
          requests = {
            cpu    = "50m"
            memory = "128Mi"
          }
          limits = {
            memory = "512Mi"
          }
        }
      }
      server = {
        resources = {
          requests = {
            cpu    = "25m"
            memory = "64Mi"
          }
          limits = {
            memory = "256Mi"
          }
        }
      }
      repoServer = {
        resources = {
          requests = {
            cpu    = "25m"
            memory = "64Mi"
          }
          limits = {
            memory = "256Mi"
          }
        }
      }
      applicationSet = {
        enabled = false
      }
    })
  ]
}

resource "helm_release" "argo_rollouts" {
  name       = "argo-rollouts"
  repository = "https://argoproj.github.io/argo-helm"
  chart      = "argo-rollouts"
  version    = "2.44.2"
  namespace  = kubernetes_namespace_v1.project["argo-rollouts"].metadata[0].name
  timeout    = 600

  values = [
    yamlencode({
      installCRDs = true
      controller = {
        replicas = 1
        resources = {
          requests = {
            cpu    = "25m"
            memory = "64Mi"
          }
          limits = {
            cpu    = "200m"
            memory = "192Mi"
          }
        }
      }
      dashboard = {
        enabled = false
      }
    })
  ]
}

resource "helm_release" "argocd_apps" {
  count = var.install_root_app ? 1 : 0

  name       = "argocd-apps"
  repository = "https://argoproj.github.io/argo-helm"
  chart      = "argocd-apps"
  version    = "2.0.2"
  namespace  = kubernetes_namespace_v1.project["argocd"].metadata[0].name
  depends_on = [helm_release.argocd, helm_release.argo_rollouts]

  values = [
    yamlencode({
      applications = {
        "break-my-cluster-root" = {
          namespace = "argocd"
          project   = "default"
          source = {
            repoURL        = var.config_repo_url
            targetRevision = var.config_repo_revision
            path           = "argocd"
          }
          destination = {
            server    = "https://kubernetes.default.svc"
            namespace = "argocd"
          }
          syncPolicy = {
            automated = {
              prune    = true
              selfHeal = true
            }
          }
        }
      }
    })
  ]
}
