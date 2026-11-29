-- Gives module 1's runtime login its password. Module 1's migration 0016 creates verify_app as a LOGIN role WITHOUT a password and its install notes set the password out of band, never in a
-- migration. The password is read from the environment of the psql process (\getenv), so it is on no command line and in no file. Run by deploy/setup.sh as the migrating role, after module 1's migrations.
\getenv pw M1_APP_PASSWORD
\if :{?pw}
\else
  \echo 'M1_APP_PASSWORD is not set'
  \quit 3
\endif
ALTER ROLE verify_app PASSWORD :'pw';
\echo 'verify_app: password set'
